package gestor

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/DevSoft-RECO/backend-creditos-go/internal/config"
	"github.com/DevSoft-RECO/backend-creditos-go/internal/db"
	"github.com/DevSoft-RECO/backend-creditos-go/internal/gcs"
	"github.com/DevSoft-RECO/backend-creditos-go/internal/models"
	"github.com/DevSoft-RECO/backend-creditos-go/internal/utils"
	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/pdfcpu/pdfcpu/pkg/api"
	"gorm.io/gorm"
)

func getUsuarioIDFromToken(c *fiber.Ctx) uint {
	var usuarioID uint = 1 // Fallback
	if claims, ok := c.Locals("userClaims").(jwt.MapClaims); ok {
		if sub, ok := claims["sub"]; ok {
			if idFloat, ok := sub.(float64); ok {
				usuarioID = uint(idFloat)
			} else if idStr, ok := sub.(string); ok {
				if parsed, err := strconv.ParseUint(idStr, 10, 32); err == nil {
					usuarioID = uint(parsed)
				}
			}
		}
	}
	return usuarioID
}

func canEditDocumento(c *fiber.Ctx, documento *models.Documento) bool {
	if isUserSuperAdmin(c) {
		return true
	}
	if len(documento.Subcategoria.PuestosAutorizados) == 0 {
		return true
	}
	usuarioID := getUsuarioIDFromToken(c)
	var userLocal models.Usuario
	if db.DB.First(&userLocal, usuarioID).Error != nil || userLocal.IDPuesto == nil {
		return false
	}
	for _, p := range documento.Subcategoria.PuestosAutorizados {
		if p.PuestoID == *userLocal.IDPuesto && p.Editar {
			return true
		}
	}
	return false
}

// ObtenerIndices devuelve los índices asociados a un documento y el total de páginas físicas.
func ObtenerIndices(c *fiber.Ctx) error {
	documentoID := c.Params("documento_id")

	var documento models.Documento
	if err := db.DB.First(&documento, documentoID).Error; err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Documento no encontrado"})
	}

	var indices []models.IndicePagina
	err := db.DB.Where("documento_id = ?", documentoID).Order("pagina_inicio ASC").Find(&indices).Error
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error al obtener índices"})
	}

	return c.JSON(fiber.Map{
		"indices":       indices,
		"total_paginas": documento.TotalPaginas,
	})
}

// InsertarPaginas inserta hojas nuevas después de una página específica. Si targetPage = total, anexa al final.
func InsertarPaginas(c *fiber.Ctx) error {
	documentoIDStr := c.Params("documento_id")
	documentoID, err := strconv.ParseUint(documentoIDStr, 10, 32)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "ID de documento inválido"})
	}

	targetPageStr := c.FormValue("target_page")
	targetPage, err := strconv.Atoi(targetPageStr)
	if err != nil || targetPage < 0 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Página objetivo inválida"})
	}

	etiqueta := c.FormValue("etiqueta") // Puede ser vacía si no quiere dejar índice

	var documento models.Documento
	if err := db.DB.Preload("Subcategoria.PuestosAutorizados").First(&documento, documentoID).Error; err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Documento Inicial no encontrado"})
	}

	// === VERIFICACIÓN DE PERMISOS ===
	usuarioID := getUsuarioIDFromToken(c)
	isSuperAdmin := false
	if claims, ok := c.Locals("userClaims").(jwt.MapClaims); ok {
		if rolesRaw, ok := claims["roles"]; ok {
			if s, ok := rolesRaw.(string); ok && s == "Super Admin" { isSuperAdmin = true }
			if ss, ok := rolesRaw.([]interface{}); ok {
				for _, r := range ss { if r == "Super Admin" { isSuperAdmin = true; break } }
			}
		}
	}

	var userLocal models.Usuario
	db.DB.First(&userLocal, usuarioID)
	isSuperAdminDB := false
	if userLocal.Roles != nil {
		var roles []string
		if err := json.Unmarshal([]byte(*userLocal.Roles), &roles); err == nil {
			for _, r := range roles { if r == "Super Admin" { isSuperAdminDB = true; break } }
		} else if strings.Contains(*userLocal.Roles, "Super Admin") { isSuperAdminDB = true }
	}

	if !isSuperAdmin && !isSuperAdminDB {
		if len(documento.Subcategoria.PuestosAutorizados) > 0 {
			authorized := false
			if userLocal.IDPuesto != nil {
				for _, p := range documento.Subcategoria.PuestosAutorizados {
					if p.PuestoID == *userLocal.IDPuesto && p.Editar { authorized = true; break }
				}
			}
			if !authorized {
				return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "No tienes permiso para modificar este documento"})
			}
		}
	}
	// === FIN VERIFICACIÓN DE PERMISOS ===

	file, err := c.FormFile("documento")
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Archivo PDF inválido"})
	}

	tempNewPath := filepath.Join(os.TempDir(), fmt.Sprintf("temp_insert_new_%d.pdf", time.Now().UnixNano()))
	if err := c.SaveFile(file, tempNewPath); err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error al guardar archivo temporal"})
	}
	defer os.Remove(tempNewPath)

	// Descargar el documento maestro desde GCS a un archivo temporal local
	masterPath, err := gcs.DescargarArchivoTemporal(c.UserContext(), documento.FilePath)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error al descargar documento maestro de GCS", "detalle": err.Error()})
	}
	defer os.Remove(masterPath)

	tempOutPath := filepath.Join(os.TempDir(), fmt.Sprintf("temp_insert_out_%d.pdf", time.Now().UnixNano()))

	pageCountMaster, err := api.PageCountFile(masterPath)
	if err != nil {
		pageCountMaster = 0
	}

	if targetPage > pageCountMaster {
		targetPage = pageCountMaster // Fallback al final si la página es mayor al total
	}

	pageCountNew, err := api.PageCountFile(tempNewPath)
	if err != nil || pageCountNew == 0 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "El archivo a insertar no tiene páginas o es inválido"})
	}

	var partsToMerge []string

	// Si insertamos después de la página 0, va al principio. Si insertamos en medio, dividimos.
	if targetPage > 0 {
		part1 := filepath.Join(os.TempDir(), fmt.Sprintf("part1_%d.pdf", time.Now().UnixNano()))
		api.TrimFile(masterPath, part1, []string{fmt.Sprintf("1-%d", targetPage)}, nil)
		partsToMerge = append(partsToMerge, part1)
		defer os.Remove(part1)
	}

	partsToMerge = append(partsToMerge, tempNewPath)

	if targetPage < pageCountMaster {
		part3 := filepath.Join(os.TempDir(), fmt.Sprintf("part3_%d.pdf", time.Now().UnixNano()))
		api.TrimFile(masterPath, part3, []string{fmt.Sprintf("%d-%d", targetPage+1, pageCountMaster)}, nil)
		partsToMerge = append(partsToMerge, part3)
		defer os.Remove(part3)
	}

	if err := api.MergeCreateFile(partsToMerge, tempOutPath, false, nil); err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error reconstruyendo PDF", "detalle": err.Error()})
	}
	defer os.Remove(tempOutPath)

	// Comprimir PDF antes de subirlo con Ghostscript
	tempOutPathComp := tempOutPath + ".compressed.pdf"
	if errComp := utils.CompressPDF(c.UserContext(), tempOutPath, tempOutPathComp); errComp == nil {
		tempOutPath = tempOutPathComp
		defer os.Remove(tempOutPathComp)
	} else {
		fmt.Printf("[WARN] No se pudo comprimir el PDF reconstruido con Ghostscript %s: %v\n", tempOutPath, errComp)
	}

	tx := db.DB.Begin()

	// 1. Físico (Subir a GCS)
	outFile, err := os.Open(tempOutPath)
	if err != nil {
		tx.Rollback()
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error al leer PDF reconstruido"})
	}
	defer outFile.Close()

	if err := gcs.SubirArchivo(c.UserContext(), documento.FilePath, outFile); err != nil {
		tx.Rollback()
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error al subir PDF reconstruido a la nube", "detalle": err.Error()})
	}

	// 1.5 Lógico: Actualizar total_paginas en BD
	if err := tx.Model(&documento).Update("total_paginas", pageCountMaster+pageCountNew).Error; err != nil {
		tx.Rollback()
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error al actualizar total de páginas en BD"})
	}

	// 2. Lógico: Actualizar índices posteriores sumando el número de hojas insertadas
	if err := tx.Model(&models.IndicePagina{}).
		Where("documento_id = ? AND pagina_inicio > ?", documento.ID, targetPage).
		Update("pagina_inicio", gorm.Expr("pagina_inicio + ?", pageCountNew)).Error; err != nil {
		tx.Rollback()
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error al actualizar índices posteriores"})
	}

	// Crear el nuevo índice si enviaron etiqueta
	var nuevoIndice *models.IndicePagina
	if etiqueta != "" {
		numeroDocumento := c.FormValue("numero_documento")
		var numDocPtr *string
		if numeroDocumento != "" {
			numDocPtr = &numeroDocumento
		}

		indice := models.IndicePagina{
			DocumentoID:     documento.ID,
			PaginaInicio:    targetPage + 1,
			TipoMovimiento:  "Inserción",
			Etiqueta:        etiqueta,
			NumeroDocumento: numDocPtr,
			UsuarioID:       getUsuarioIDFromToken(c),
		}
		fechaVencimiento := c.FormValue("fecha_vencimiento")
		if fechaVencimiento != "" {
			if parsedDate, err := time.Parse("2006-01-02", fechaVencimiento); err == nil {
				indice.FechaVencimiento = &parsedDate
			}
		}
		tipoFecha := strings.TrimSpace(c.FormValue("tipo_fecha"))
		if tipoFecha != "" {
			indice.TipoFecha = &tipoFecha
		}
		if err := tx.Create(&indice).Error; err != nil {
			tx.Rollback()
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error al guardar el índice lógico"})
		}
		nuevoIndice = &indice
	}

	tx.Commit()
	return c.JSON(fiber.Map{"message": "Inserción exitosa", "indice": nuevoIndice})
}

// ReemplazarPaginaEspecifica reemplaza una hoja específica del PDF. No afecta los números de página de otros índices.
func ReemplazarPaginaEspecifica(c *fiber.Ctx) error {
	documentoIDStr := c.Params("documento_id")
	documentoID, err := strconv.ParseUint(documentoIDStr, 10, 32)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "ID de documento inválido"})
	}

	targetPageStr := c.FormValue("target_page")
	targetPage, err := strconv.Atoi(targetPageStr)
	if err != nil || targetPage < 1 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Página objetivo inválida"})
	}

	var documento models.Documento
	if err := db.DB.Preload("Subcategoria.PuestosAutorizados").Preload("Subcategoria.Categoria").Preload("Asociado").First(&documento, documentoID).Error; err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Documento no encontrado"})
	}

	// === VERIFICACIÓN DE PERMISOS ===
	usuarioID_Rep := getUsuarioIDFromToken(c)
	isSuperAdmin_Rep := false
	if claims, ok := c.Locals("userClaims").(jwt.MapClaims); ok {
		if rolesRaw, ok := claims["roles"]; ok {
			if s, ok := rolesRaw.(string); ok && s == "Super Admin" { isSuperAdmin_Rep = true }
			if ss, ok := rolesRaw.([]interface{}); ok {
				for _, r := range ss { if r == "Super Admin" { isSuperAdmin_Rep = true; break } }
			}
		}
	}
	var userLocal_Rep models.Usuario
	db.DB.First(&userLocal_Rep, usuarioID_Rep)
	isSuperAdminDB_Rep := false
	if userLocal_Rep.Roles != nil {
		var roles []string
		if err := json.Unmarshal([]byte(*userLocal_Rep.Roles), &roles); err == nil {
			for _, r := range roles { if r == "Super Admin" { isSuperAdminDB_Rep = true; break } }
		} else if strings.Contains(*userLocal_Rep.Roles, "Super Admin") { isSuperAdminDB_Rep = true }
	}
	if !isSuperAdmin_Rep && !isSuperAdminDB_Rep {
		if len(documento.Subcategoria.PuestosAutorizados) > 0 {
			authorized := false
			if userLocal_Rep.IDPuesto != nil {
				for _, p := range documento.Subcategoria.PuestosAutorizados {
					if p.PuestoID == *userLocal_Rep.IDPuesto && p.Editar { authorized = true; break }
				}
			}
			if !authorized {
				return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "No tienes permiso para modificar este documento"})
			}
		}
	}
	// === FIN VERIFICACIÓN DE PERMISOS ===

	file, err := c.FormFile("documento") // La nueva hoja
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Archivo PDF de reemplazo inválido"})
	}

	tempNewPath := filepath.Join(os.TempDir(), fmt.Sprintf("temp_rep_new_%d.pdf", time.Now().UnixNano()))
	if err := c.SaveFile(file, tempNewPath); err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error guardando temporal"})
	}
	defer os.Remove(tempNewPath)

	// Descargar el documento maestro desde GCS a un archivo temporal local
	masterPath, err := gcs.DescargarArchivoTemporal(c.UserContext(), documento.FilePath)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error al descargar documento maestro de GCS", "detalle": err.Error()})
	}
	defer os.Remove(masterPath)

	pageCount, err := api.PageCountFile(masterPath)
	if err != nil || targetPage > pageCount {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "La página indicada supera el total de páginas del documento"})
	}

	tempOutPath := filepath.Join(os.TempDir(), fmt.Sprintf("temp_rep_out_%d.pdf", time.Now().UnixNano()))

	var partsToMerge []string

	if targetPage > 1 {
		part1 := filepath.Join(os.TempDir(), fmt.Sprintf("part1_%d.pdf", time.Now().UnixNano()))
		api.TrimFile(masterPath, part1, []string{fmt.Sprintf("1-%d", targetPage-1)}, nil)
		partsToMerge = append(partsToMerge, part1)
		defer os.Remove(part1)
	}

	partsToMerge = append(partsToMerge, tempNewPath)

	if targetPage < pageCount {
		part3 := filepath.Join(os.TempDir(), fmt.Sprintf("part3_%d.pdf", time.Now().UnixNano()))
		api.TrimFile(masterPath, part3, []string{fmt.Sprintf("%d-%d", targetPage+1, pageCount)}, nil)
		partsToMerge = append(partsToMerge, part3)
		defer os.Remove(part3)
	}

	if err := api.MergeCreateFile(partsToMerge, tempOutPath, false, nil); err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error reconstruyendo PDF", "detalle": err.Error()})
	}
	defer os.Remove(tempOutPath)

	// Comprimir PDF antes de subirlo con Ghostscript
	tempOutPathComp := tempOutPath + ".compressed.pdf"
	if errComp := utils.CompressPDF(c.UserContext(), tempOutPath, tempOutPathComp); errComp == nil {
		tempOutPath = tempOutPathComp
		defer os.Remove(tempOutPathComp)
	} else {
		fmt.Printf("[WARN] No se pudo comprimir el PDF reconstruido con Ghostscript %s: %v\n", tempOutPath, errComp)
	}

	tx := db.DB.Begin()

	// --- RESGUARDO DE HOJA EN PAPELERA ---
	tempPageTrash := filepath.Join(os.TempDir(), fmt.Sprintf("page_trash_%d.pdf", time.Now().UnixNano()))
	if errTrim := api.TrimFile(masterPath, tempPageTrash, []string{strconv.Itoa(targetPage)}, nil); errTrim == nil {
		defer os.Remove(tempPageTrash)

		timestamp := time.Now().Unix()
		fileNameTrash := fmt.Sprintf("hoja_rem_%d_%d_%d.pdf", documento.ID, targetPage, timestamp)
		gcsTrashPath := fmt.Sprintf("%s/papelera/asociado_%d/%s", config.Envs.GCSPathPrefix, documento.AsociadoID, fileNameTrash)

		fileToUpload, errOpen := os.Open(tempPageTrash)
		if errOpen == nil {
			if errSubida := gcs.SubirArchivo(c.UserContext(), gcsTrashPath, fileToUpload); errSubida == nil {
				docEliminado := models.DocumentoEliminado{
					DocumentoIDOriginal: documento.ID,
					AsociadoID:          documento.AsociadoID,
					SubcategoriaID:      documento.SubcategoriaID,
					NombreSubcategoria:  fmt.Sprintf("Pág. %d (Reemplazada de %s)", targetPage, documento.Subcategoria.Nombre),
					NombreCategoria:     documento.Subcategoria.Categoria.Nombre,
					NombreAsociado:      documento.Asociado.NombreCompleto,
					FilePathOriginal:    documento.FilePath,
					FilePathPapelera:    gcsTrashPath,
					TotalPaginas:        1,
					UsuarioEliminoID:    usuarioID_Rep,
				}
				if errCreate := tx.Create(&docEliminado).Error; errCreate != nil {
					fmt.Printf("[WARN] No se pudo crear registro de papelera en BD: %v\n", errCreate)
				}
			} else {
				fmt.Printf("[WARN] No se pudo subir hoja a papelera en GCS: %v\n", errSubida)
			}
			fileToUpload.Close()
		} else {
			fmt.Printf("[WARN] No se pudo abrir hoja temporal de papelera: %v\n", errOpen)
		}
	} else {
		fmt.Printf("[WARN] No se pudo recortar hoja para papelera: %v\n", errTrim)
	}
	// --- FIN RESGUARDO ---

	// 1. Físico (Subir a GCS)
	outFile, err := os.Open(tempOutPath)
	if err != nil {
		tx.Rollback()
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error al leer PDF reconstruido"})
	}
	defer outFile.Close()

	if err := gcs.SubirArchivo(c.UserContext(), documento.FilePath, outFile); err != nil {
		tx.Rollback()
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error al subir PDF reconstruido a la nube", "detalle": err.Error()})
	}

	// 2. Lógico: Actualizar fecha y usuario si existe un índice apuntando a esta página exacta
	var indice models.IndicePagina
	if err := tx.Where("documento_id = ? AND pagina_inicio = ?", documento.ID, targetPage).First(&indice).Error; err == nil {
		indice.UsuarioID = getUsuarioIDFromToken(c)
		indice.TipoMovimiento = "Reemplazo"
		tx.Save(&indice)
	}

	tx.Commit()
	return c.JSON(fiber.Map{"message": "Página reemplazada exitosamente"})
}

// EliminarPaginaEspecifica elimina una página dada por número y actualiza índices en cascada.
func EliminarPaginaEspecifica(c *fiber.Ctx) error {
	documentoIDStr := c.Params("documento_id")
	documentoID, err := strconv.ParseUint(documentoIDStr, 10, 32)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "ID de documento inválido"})
	}

	targetPageStr := c.FormValue("target_page")
	targetPage, err := strconv.Atoi(targetPageStr)
	if err != nil || targetPage < 1 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Página objetivo inválida"})
	}

	var documento models.Documento
	if err := db.DB.Preload("Subcategoria.PuestosAutorizados").Preload("Subcategoria.Categoria").Preload("Asociado").First(&documento, documentoID).Error; err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Documento no encontrado"})
	}

	// === VERIFICACIÓN DE PERMISOS ===
	usuarioID_Del := getUsuarioIDFromToken(c)
	isSuperAdmin_Del := false
	if claims, ok := c.Locals("userClaims").(jwt.MapClaims); ok {
		if rolesRaw, ok := claims["roles"]; ok {
			if s, ok := rolesRaw.(string); ok && s == "Super Admin" { isSuperAdmin_Del = true }
			if ss, ok := rolesRaw.([]interface{}); ok {
				for _, r := range ss { if r == "Super Admin" { isSuperAdmin_Del = true; break } }
			}
		}
	}
	var userLocal_Del models.Usuario
	db.DB.First(&userLocal_Del, usuarioID_Del)
	isSuperAdminDB_Del := false
	if userLocal_Del.Roles != nil {
		var roles []string
		if err := json.Unmarshal([]byte(*userLocal_Del.Roles), &roles); err == nil {
			for _, r := range roles { if r == "Super Admin" { isSuperAdminDB_Del = true; break } }
		} else if strings.Contains(*userLocal_Del.Roles, "Super Admin") { isSuperAdminDB_Del = true }
	}
	if !isSuperAdmin_Del && !isSuperAdminDB_Del {
		if len(documento.Subcategoria.PuestosAutorizados) > 0 {
			authorized := false
			if userLocal_Del.IDPuesto != nil {
				for _, p := range documento.Subcategoria.PuestosAutorizados {
					if p.PuestoID == *userLocal_Del.IDPuesto && p.Editar { authorized = true; break }
				}
			}
			if !authorized {
				return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "No tienes permiso para modificar este documento"})
			}
		}
	}
	// === FIN VERIFICACIÓN DE PERMISOS ===

	// Descargar el documento maestro desde GCS a un archivo temporal local
	masterPath, err := gcs.DescargarArchivoTemporal(c.UserContext(), documento.FilePath)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error al descargar documento maestro de GCS", "detalle": err.Error()})
	}
	defer os.Remove(masterPath)

	pageCount, err := api.PageCountFile(masterPath)
	if err != nil || targetPage > pageCount {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "La página indicada es inválida o supera el total"})
	}

	if pageCount <= 1 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "No se puede eliminar la única página del documento"})
	}

	tempOutPath := filepath.Join(os.TempDir(), fmt.Sprintf("temp_del_out_%d.pdf", time.Now().UnixNano()))

	var partsToMerge []string

	if targetPage > 1 {
		part1 := filepath.Join(os.TempDir(), fmt.Sprintf("part1_%d.pdf", time.Now().UnixNano()))
		api.TrimFile(masterPath, part1, []string{fmt.Sprintf("1-%d", targetPage-1)}, nil)
		partsToMerge = append(partsToMerge, part1)
		defer os.Remove(part1)
	}

	if targetPage < pageCount {
		part3 := filepath.Join(os.TempDir(), fmt.Sprintf("part3_%d.pdf", time.Now().UnixNano()))
		api.TrimFile(masterPath, part3, []string{fmt.Sprintf("%d-%d", targetPage+1, pageCount)}, nil)
		partsToMerge = append(partsToMerge, part3)
		defer os.Remove(part3)
	}

	if err := api.MergeCreateFile(partsToMerge, tempOutPath, false, nil); err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error reconstruyendo PDF", "detalle": err.Error()})
	}
	defer os.Remove(tempOutPath)

	// Comprimir PDF antes de subirlo con Ghostscript
	tempOutPathComp := tempOutPath + ".compressed.pdf"
	if errComp := utils.CompressPDF(c.UserContext(), tempOutPath, tempOutPathComp); errComp == nil {
		tempOutPath = tempOutPathComp
		defer os.Remove(tempOutPathComp)
	} else {
		fmt.Printf("[WARN] No se pudo comprimir el PDF reconstruido con Ghostscript %s: %v\n", tempOutPath, errComp)
	}

	tx := db.DB.Begin()

	// --- RESGUARDO DE HOJA EN PAPELERA ---
	tempPageTrash := filepath.Join(os.TempDir(), fmt.Sprintf("page_trash_%d.pdf", time.Now().UnixNano()))
	if errTrim := api.TrimFile(masterPath, tempPageTrash, []string{strconv.Itoa(targetPage)}, nil); errTrim == nil {
		defer os.Remove(tempPageTrash)

		var fileSizeTrash int64 = 0
		if fileInfoTrash, errStatTrash := os.Stat(tempPageTrash); errStatTrash == nil {
			fileSizeTrash = fileInfoTrash.Size()
		}

		timestamp := time.Now().Unix()
		fileNameTrash := fmt.Sprintf("hoja_del_%d_%d_%d.pdf", documento.ID, targetPage, timestamp)
		gcsTrashPath := fmt.Sprintf("%s/papelera/asociado_%d/%s", config.Envs.GCSPathPrefix, documento.AsociadoID, fileNameTrash)

		fileToUpload, errOpen := os.Open(tempPageTrash)
		if errOpen == nil {
			if errSubida := gcs.SubirArchivo(c.UserContext(), gcsTrashPath, fileToUpload); errSubida == nil {
				docEliminado := models.DocumentoEliminado{
					DocumentoIDOriginal: documento.ID,
					AsociadoID:          documento.AsociadoID,
					SubcategoriaID:      documento.SubcategoriaID,
					NombreSubcategoria:  fmt.Sprintf("Pág. %d (Eliminada de %s)", targetPage, documento.Subcategoria.Nombre),
					NombreCategoria:     documento.Subcategoria.Categoria.Nombre,
					NombreAsociado:      documento.Asociado.NombreCompleto,
					FilePathOriginal:    documento.FilePath,
					FilePathPapelera:    gcsTrashPath,
					TotalPaginas:        1,
					Tamano:              fileSizeTrash,
					UsuarioEliminoID:    usuarioID_Del,
				}
				if errCreate := tx.Create(&docEliminado).Error; errCreate != nil {
					fmt.Printf("[WARN] No se pudo crear registro de papelera en BD: %v\n", errCreate)
				}
			} else {
				fmt.Printf("[WARN] No se pudo subir hoja a papelera en GCS: %v\n", errSubida)
			}
			fileToUpload.Close()
		} else {
			fmt.Printf("[WARN] No se pudo abrir hoja temporal de papelera: %v\n", errOpen)
		}
	} else {
		fmt.Printf("[WARN] No se pudo recortar hoja para papelera: %v\n", errTrim)
	}
	// --- FIN RESGUARDO ---

	var fileSize int64 = 0
	if fileInfo, errStat := os.Stat(tempOutPath); errStat == nil {
		fileSize = fileInfo.Size()
	}

	// 1. Físico (Subir a GCS)
	outFile, err := os.Open(tempOutPath)
	if err != nil {
		tx.Rollback()
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error al leer PDF reconstruido"})
	}
	defer outFile.Close()

	if err := gcs.SubirArchivo(c.UserContext(), documento.FilePath, outFile); err != nil {
		tx.Rollback()
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error al subir PDF reconstruido a la nube", "detalle": err.Error()})
	}

	// 1.5 Lógico: Actualizar total_paginas y tamano en BD
	if err := tx.Model(&documento).Updates(map[string]interface{}{
		"total_paginas": pageCount - 1,
		"tamano":        fileSize,
	}).Error; err != nil {
		tx.Rollback()
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error al actualizar total de páginas en BD"})
	}

	// 2. Lógico: Cascada inteligente de índices
	// Si existe un índice en targetPage, solo se elimina si era la única/última hoja de ese bloque
	// (es decir, si era la última página del PDF o si targetPage+1 ya tiene su propio índice).
	// Si targetPage+1 NO tiene índice, el bloque tenía 2+ hojas, por lo que el índice se conserva en targetPage.
	var nextPageIdxCount int64
	if targetPage < pageCount {
		tx.Model(&models.IndicePagina{}).
			Where("documento_id = ? AND pagina_inicio = ?", documento.ID, targetPage+1).
			Count(&nextPageIdxCount)
	}
	if targetPage >= pageCount || nextPageIdxCount > 0 {
		tx.Where("documento_id = ? AND pagina_inicio = ?", documento.ID, targetPage).Delete(&models.IndicePagina{})
	}

	// Operación en cascada: restar 1 a página de inicio de índices posteriores
	if err := tx.Model(&models.IndicePagina{}).
		Where("documento_id = ? AND pagina_inicio > ?", documento.ID, targetPage).
		Update("pagina_inicio", gorm.Expr("pagina_inicio - 1")).Error; err != nil {
		tx.Rollback()
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error al actualizar índices en cascada"})
	}

	// Red de seguridad: purgar cualquier índice huérfano fuera del nuevo rango de páginas
	newTotalPages := pageCount - 1
	tx.Where("documento_id = ? AND pagina_inicio > ?", documento.ID, newTotalPages).Delete(&models.IndicePagina{})

	tx.Commit()
	return c.JSON(fiber.Map{"message": "Página eliminada y cascada actualizada"})
}

// CrearIndice permite registrar un nuevo índice lógico sobre una página existente del PDF sin modificar el archivo físico.
func CrearIndice(c *fiber.Ctx) error {
	documentoIDStr := c.Params("documento_id")
	documentoID, err := strconv.ParseUint(documentoIDStr, 10, 32)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "ID de documento inválido"})
	}

	var documento models.Documento
	if err := db.DB.Preload("Subcategoria.PuestosAutorizados").First(&documento, uint(documentoID)).Error; err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Documento no encontrado"})
	}

	if !canEditDocumento(c, &documento) {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "No tienes permiso para agregar índices a este documento"})
	}

	var input struct {
		PaginaInicio     int     `json:"pagina_inicio"`
		Etiqueta         string  `json:"etiqueta"`
		NumeroDocumento  *string `json:"numero_documento"`
		TipoFecha        *string `json:"tipo_fecha"`
		FechaVencimiento *string `json:"fecha_vencimiento"`
	}

	if err := c.BodyParser(&input); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Cuerpo de solicitud inválido"})
	}

	if strings.TrimSpace(input.Etiqueta) == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "La etiqueta no puede estar vacía"})
	}

	maxPage := documento.TotalPaginas
	if input.PaginaInicio < 1 || (maxPage > 0 && input.PaginaInicio > maxPage) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": fmt.Sprintf("La página debe estar entre 1 y %d", maxPage),
		})
	}

	var existing int64
	db.DB.Model(&models.IndicePagina{}).
		Where("documento_id = ? AND pagina_inicio = ?", documento.ID, input.PaginaInicio).
		Count(&existing)
	if existing > 0 {
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "Ya existe un índice asignado a esa página"})
	}

	indice := models.IndicePagina{
		DocumentoID:    documento.ID,
		PaginaInicio:   input.PaginaInicio,
		TipoMovimiento: "Manual",
		Etiqueta:       strings.TrimSpace(input.Etiqueta),
		UsuarioID:      getUsuarioIDFromToken(c),
	}

	if input.NumeroDocumento != nil && strings.TrimSpace(*input.NumeroDocumento) != "" {
		trimmed := strings.TrimSpace(*input.NumeroDocumento)
		indice.NumeroDocumento = &trimmed
	}

	if input.FechaVencimiento != nil && strings.TrimSpace(*input.FechaVencimiento) != "" {
		dateStr := strings.TrimSpace(*input.FechaVencimiento)
		parsedDate, err := time.Parse("2006-01-02", dateStr)
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Fecha con formato inválido (debe ser AAAA-MM-DD)"})
		}
		indice.FechaVencimiento = &parsedDate
		if input.TipoFecha != nil && strings.TrimSpace(*input.TipoFecha) != "" {
			trimmedTipo := strings.TrimSpace(*input.TipoFecha)
			indice.TipoFecha = &trimmedTipo
		}
	}

	if err := db.DB.Create(&indice).Error; err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error al crear el índice"})
	}

	return c.Status(fiber.StatusCreated).JSON(fiber.Map{"message": "Índice creado exitosamente", "indice": indice})
}

// ActualizarIndice permite modificar la etiqueta, página, número de documento y fecha de un índice.
func ActualizarIndice(c *fiber.Ctx) error {
	indiceIDStr := c.Params("id")
	indiceID, err := strconv.ParseUint(indiceIDStr, 10, 32)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "ID de índice inválido"})
	}

	var input struct {
		PaginaInicio     *int    `json:"pagina_inicio"`
		Etiqueta         string  `json:"etiqueta"`
		NumeroDocumento  *string `json:"numero_documento"`
		TipoFecha        *string `json:"tipo_fecha"`
		FechaVencimiento *string `json:"fecha_vencimiento"`
	}

	if err := c.BodyParser(&input); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Cuerpo de solicitud inválido"})
	}

	if strings.TrimSpace(input.Etiqueta) == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "La etiqueta no puede estar vacía"})
	}

	var indice models.IndicePagina
	if err := db.DB.First(&indice, uint(indiceID)).Error; err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Índice no encontrado"})
	}

	var documento models.Documento
	if err := db.DB.Preload("Subcategoria.PuestosAutorizados").First(&documento, indice.DocumentoID).Error; err == nil {
		if !canEditDocumento(c, &documento) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "No tienes permiso para actualizar índices en este documento"})
		}
		if input.PaginaInicio != nil {
			newPage := *input.PaginaInicio
			if newPage < 1 || (documento.TotalPaginas > 0 && newPage > documento.TotalPaginas) {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
					"error": fmt.Sprintf("La página debe estar entre 1 y %d", documento.TotalPaginas),
				})
			}
			if newPage != indice.PaginaInicio {
				var conflict int64
				db.DB.Model(&models.IndicePagina{}).
					Where("documento_id = ? AND pagina_inicio = ? AND id <> ?", documento.ID, newPage, indice.ID).
					Count(&conflict)
				if conflict > 0 {
					return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "Ya existe otro índice en esa página"})
				}
				indice.PaginaInicio = newPage
			}
		}
	}

	indice.Etiqueta = strings.TrimSpace(input.Etiqueta)

	if input.NumeroDocumento != nil && strings.TrimSpace(*input.NumeroDocumento) != "" {
		trimmedNum := strings.TrimSpace(*input.NumeroDocumento)
		indice.NumeroDocumento = &trimmedNum
	} else {
		indice.NumeroDocumento = nil
	}

	if input.FechaVencimiento != nil && strings.TrimSpace(*input.FechaVencimiento) != "" {
		dateStr := strings.TrimSpace(*input.FechaVencimiento)
		if parsedDate, err := time.Parse("2006-01-02", dateStr); err == nil {
			indice.FechaVencimiento = &parsedDate
			if input.TipoFecha != nil && strings.TrimSpace(*input.TipoFecha) != "" {
				trimmedTipo := strings.TrimSpace(*input.TipoFecha)
				indice.TipoFecha = &trimmedTipo
			} else {
				indice.TipoFecha = nil
			}
		} else {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Fecha de vencimiento con formato inválido (debe ser AAAA-MM-DD)"})
		}
	} else {
		indice.FechaVencimiento = nil
		indice.TipoFecha = nil
	}

	if err := db.DB.Save(&indice).Error; err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error al actualizar el índice"})
	}

	return c.JSON(fiber.Map{"message": "Índice actualizado exitosamente", "indice": indice})
}

// EliminarIndice elimina un índice lógico (solo etiqueta, NO borra páginas del PDF). Exclusivo para Super Admin.
func EliminarIndice(c *fiber.Ctx) error {
	if !isUserSuperAdmin(c) {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "Solo un Super Admin puede eliminar índices"})
	}

	indiceIDStr := c.Params("id")
	indiceID, err := strconv.ParseUint(indiceIDStr, 10, 32)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "ID de índice inválido"})
	}

	var indice models.IndicePagina
	if err := db.DB.First(&indice, uint(indiceID)).Error; err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Índice no encontrado"})
	}

	if err := db.DB.Delete(&indice).Error; err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Error al eliminar el índice"})
	}

	return c.JSON(fiber.Map{"message": "Índice eliminado exitosamente"})
}

