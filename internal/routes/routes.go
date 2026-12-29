package routes

import (
	"github.com/DevSoft-RECO/backend-creditos-go/internal/config"
	"github.com/DevSoft-RECO/backend-creditos-go/internal/handlers"
	"github.com/DevSoft-RECO/backend-creditos-go/internal/handlers/formatos"
	"github.com/DevSoft-RECO/backend-creditos-go/internal/handlers/gestor"
	"github.com/DevSoft-RECO/backend-creditos-go/internal/handlers/manuales"
	"github.com/DevSoft-RECO/backend-creditos-go/internal/middleware"

	"github.com/gofiber/fiber/v2"
)

func SetupRoutes(app *fiber.App) {
	api := app.Group("/api")

	// Auth & SSO (Cookies HttpOnly)
	api.Post("/sso/exchange", handlers.SSOExchangeHandler)
	api.Post("/sso/logout", handlers.SSOLogoutHandler)
	api.Get("/me", handlers.MeHandler)
	api.Post("/broadcasting/auth", middleware.AuthRequired, handlers.BroadcastingAuthHandler)
	api.Post("/sso/heartbeat", middleware.AuthRequired, handlers.SSOHeartbeatHandler)

	// Módulo Gestor Documental (Real) - Protegido
	gestorGroup := api.Group("/gestor", middleware.AuthRequired)
	gestorGroup.Get("/categorias", gestor.GetCategorias)
	gestorGroup.Post("/categorias", gestor.CreateCategoria)
	gestorGroup.Put("/categorias/:id", gestor.UpdateCategoria)

	gestorGroup.Post("/subcategorias", gestor.CreateSubcategoria)
	gestorGroup.Put("/subcategorias/:id", gestor.UpdateSubcategoria)

	// Puestos (Sincronización y listado)
	gestorGroup.Get("/puestos", gestor.GetPuestos)
	gestorGroup.Post("/puestos/sync", gestor.SyncPuestos)

	// Asociados
	gestorGroup.Get("/asociados/search", gestor.BuscarAsociado)
	gestorGroup.Post("/asociados", gestor.CrearAsociado)
	gestorGroup.Get("/asociados/:id", gestor.ObtenerAsociado)
	gestorGroup.Get("/asociados/:id/actividad", gestor.ObtenerActividadAsociado)
	gestorGroup.Put("/asociados/:id", gestor.UpdateAsociado)
	gestorGroup.Get("/admin/asociados", gestor.GetAdminAsociados)
	gestorGroup.Delete("/admin/asociados/:id", gestor.DeleteAdminAsociado)

	// Documentos (Expediente)
	gestorGroup.Get("/asociados/:asociado_id/expediente", gestor.ObtenerExpediente)
	gestorGroup.Post("/documentos/upload", gestor.SubirDocumento)
	gestorGroup.Get("/documentos/:documento_id/url", gestor.GenerarURLDocumento)
	gestorGroup.Delete("/documentos/:documento_id/eliminar-completo", gestor.EliminarDocumentoCompleto)
	gestorGroup.Delete("/documentos/:documento_id/eliminar-papelera", gestor.EliminarDocumentoPapelera)
	gestorGroup.Put("/documentos/:documento_id/mover", gestor.MoverDocumento)

	// Papelera de Reciclaje
	gestorGroup.Delete("/papelera/purgar-masivo", gestor.PurgarPapeleraMasivo)
	gestorGroup.Post("/papelera/previsualizar-purga", gestor.PrevisualizarPurgaMasiva)
	gestorGroup.Get("/papelera/general", gestor.ObtenerPapeleraGeneral)
	gestorGroup.Get("/papelera/mi-buzon", gestor.ObtenerPapeleraUsuario)
	gestorGroup.Put("/papelera/:id/asignar", gestor.AsignarDocumentoPapelera)
	gestorGroup.Get("/papelera/:id/descargar", gestor.DescargarDocumentoPapelera)
	gestorGroup.Delete("/papelera/:id/eliminar-permanente", gestor.EliminarDocumentoPermanente)
	gestorGroup.Get("/papelera/usuarios", gestor.ObtenerUsuarios)
	gestorGroup.Get("/asociados/:id/papelera", gestor.ObtenerPapeleraAsociado)
	gestorGroup.Get("/papelera/:id/url", gestor.GenerarURLDocumentoPapelera)

	// Operaciones Quirúrgicas (Índices y Manipulación por Página)
	gestorGroup.Get("/documentos/:documento_id/indices", gestor.ObtenerIndices)
	gestorGroup.Post("/documentos/:documento_id/indices", gestor.CrearIndice)
	gestorGroup.Post("/documentos/:documento_id/insertar", gestor.InsertarPaginas)
	gestorGroup.Post("/documentos/:documento_id/reemplazar", gestor.ReemplazarPaginaEspecifica)
	gestorGroup.Delete("/documentos/:documento_id/eliminar", gestor.EliminarPaginaEspecifica)
	gestorGroup.Put("/indices/:id", gestor.ActualizarIndice)
	gestorGroup.Delete("/indices/:id", gestor.EliminarIndice)
	gestorGroup.Get("/busqueda/documento/:numero", gestor.BuscarDocumentoPorNumero)
	gestorGroup.Get("/dashboard/stats", middleware.RequirePermission("ver-dashboard-hum-norm"), gestor.GetDashboardStats)
	gestorGroup.Get("/dashboard/gcs-size", middleware.RequirePermission("ver-dashboard-hum-norm"), gestor.GetGCSStorageSize)

	// Reportes Exportación (CSV)
	reportesGroup := gestorGroup.Group("/exportar", middleware.RequirePermission("reportes_hum"))
	reportesGroup.Get("/unificado", gestor.ExportarReporteUnificado)

	// Módulo Independiente de Manuales (Biblioteca de Documentación) - Protegido
	manualesGroup := api.Group("/manuales", middleware.AuthRequired)
	// Lectores generales (por puesto)
	manualesGroup.Get("/biblioteca", manuales.GetBibliotecaManuales)
	manualesGroup.Get("/documentos/:id/url", manuales.GenerarURLManual)
	// Admin (Super Admin o permiso admin_biblioteca)
	manualesGroup.Get("/admin/documentos", manuales.GetAdminManuales)
	manualesGroup.Get("/admin/categorias", manuales.GetAdminCategorias)
	manualesGroup.Post("/categorias", manuales.CreateCategoria)
	manualesGroup.Put("/categorias/:id", manuales.UpdateCategoria)
	manualesGroup.Post("/subcategorias", manuales.CreateSubcategoria)
	manualesGroup.Put("/subcategorias/:id", manuales.UpdateSubcategoria)
	manualesGroup.Post("/carpetas", manuales.CreateCarpeta)
	manualesGroup.Put("/carpetas/:id", manuales.UpdateCarpeta)
	manualesGroup.Post("/documentos/upload", manuales.SubirManual)
	manualesGroup.Put("/documentos/:id", manuales.UpdateManual)
	manualesGroup.Delete("/documentos/:id", manuales.DeleteManual)

	// Hojas de Actualización Versionadas
	manualesGroup.Post("/documentos/:id/actualizaciones", manuales.SubirActualizacion)
	manualesGroup.Delete("/actualizaciones/:id", manuales.DeleteActualizacion)
	manualesGroup.Get("/actualizaciones/:id/url", manuales.GenerarURLActualizacion)

	// Reportería de Normativas - Protegido exclusivamente con el permiso "reportes_normativas"
	reportesNormativasGroup := manualesGroup.Group("/reportes", middleware.RequirePermission("reportes_normativas"))
	reportesNormativasGroup.Get("/filtros", manuales.GetReporteNormativasFiltros)
	reportesNormativasGroup.Get("/listado", manuales.GetReporteNormativas)
	reportesNormativasGroup.Get("/exportar", manuales.ExportarReporteNormativasCSV)

	// === MÓDULO DE FORMATOS INSTITUCIONALES ===
	formatosGroup := api.Group("/formatos", middleware.AuthRequired)
	// Catálogo y accesos generales (con validación de permisos por puesto)
	formatosGroup.Get("/catalogo", formatos.GetCatalogoFormatos)
	formatosGroup.Get("/areas", formatos.GetAreas)
	formatosGroup.Get("/documentos/:id/ver", formatos.VerFormato)
	formatosGroup.Get("/documentos/:id/descargar", formatos.DescargarFormato)
	formatosGroup.Get("/puestos", formatos.GetPuestosFormatos)

	// Administración de Formatos (Super Admin o permiso admin_formatos / admin_biblioteca)
	formatosAdminGroup := formatosGroup.Group("/admin")
	formatosAdminGroup.Get("/documentos", formatos.GetAdminFormatos)
	formatosAdminGroup.Get("/exportar", formatos.ExportarReporteFormatosCSV)
	formatosAdminGroup.Post("/documentos/upload", formatos.SubirFormato)
	formatosAdminGroup.Put("/documentos/:id", formatos.UpdateFormato)
	formatosAdminGroup.Delete("/documentos/:id", formatos.DeleteFormato)
	formatosAdminGroup.Post("/areas", formatos.CreateArea)
	formatosAdminGroup.Put("/areas/:id", formatos.UpdateArea)
	formatosAdminGroup.Delete("/areas/:id", formatos.DeleteArea)

	// Servir archivos subidos (Deshabilitado: migrado a almacenamiento GCS con URLs firmadas temporales)
	// app.Static("/uploads", "./uploads")

	// Health check
	app.Get("/", func(c *fiber.Ctx) error {
		return c.JSON(fiber.Map{
			"status": "ok",
			"app":    "Yaman Kutx Ecosistema API (Go)",
		})
	})

	// === BACKUP SYSTEM ===
	// Rutas internas de respaldo llamadas por la APP_MADRE (Firmadas con HMAC)
	api.Post("/internal/backup", handlers.GenerateBackupHandler)
	api.Delete("/internal/backup", handlers.DeleteBackupHandler)
	api.Get("/internal/download-backup", handlers.DownloadBackupHandler)

	// 🕷️ 8. Arquitectura Anti-JSON (Capa de redirección)
	app.Get("/login", func(c *fiber.Ctx) error {
		return c.Redirect(config.Envs.FrontendURL + "/login?session_expired=true")
	})
}
