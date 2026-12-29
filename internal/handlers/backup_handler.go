package handlers

// ==========================================
// === BACKUP SYSTEM ===
// Handler para el Sistema de Respaldos en Go (APP9 Gestor Documentario / HUM)
// ==========================================

import (
	"bytes"
	"compress/gzip"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/DevSoft-RECO/backend-creditos-go/internal/config"
	"github.com/gofiber/fiber/v2"
)

var (
	safeAppKeyRe   = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	safeFilenameRe = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,128}$`)
)

func isSafeCallbackURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

func resolveSafeBackupPath(filename string) (string, bool) {
	if !safeFilenameRe.MatchString(filename) || strings.Contains(filename, "..") {
		return "", false
	}
	baseDir, err := filepath.Abs("./backups")
	if err != nil {
		return "", false
	}
	target := filepath.Join(baseDir, filepath.Base(filename))
	if !strings.HasPrefix(target, baseDir+string(filepath.Separator)) {
		return "", false
	}
	return target, true
}

// GenerateBackupHandler inicia el backup en background
// POST /api/internal/backup
func GenerateBackupHandler(c *fiber.Ctx) error {
	token := strings.TrimSpace(config.Envs.BackupMadreToken)
	if token == "" {
		return c.Status(500).JSON(fiber.Map{"error": "BACKUP_MADRE_TOKEN no configurado"})
	}

	signature := c.Get("X-Signature")
	timestampStr := c.Get("X-Timestamp")

	timestamp, err := strconv.ParseInt(timestampStr, 10, 64)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Timestamp inválido"})
	}

	if mathAbs(time.Now().Unix()-timestamp) > 300 {
		return c.Status(403).JSON(fiber.Map{"error": "Petición expirada"})
	}

	bodyBytes := c.Body()

	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte(fmt.Sprintf("%d%s", timestamp, string(bodyBytes))))
	expectedSignature := hex.EncodeToString(mac.Sum(nil))

	if !hmac.Equal([]byte(expectedSignature), []byte(signature)) {
		log.Println("Backup Go: Firma inválida recibida de la Madre.")
		return c.Status(401).JSON(fiber.Map{"error": "Firma no coincide o no autorizada"})
	}

	var requestData struct {
		CallbackURL string `json:"callback_url"`
		UserID      int    `json:"user_id"`
		AppKey      string `json:"app_key"`
	}

	if err := json.Unmarshal(bodyBytes, &requestData); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Payload inválido"})
	}
	if !safeAppKeyRe.MatchString(requestData.AppKey) {
		return c.Status(400).JSON(fiber.Map{"error": "app_key inválido"})
	}
	if !isSafeCallbackURL(requestData.CallbackURL) {
		return c.Status(400).JSON(fiber.Map{"error": "callback_url inválido"})
	}

	backupDir := "./backups"
	if err := os.MkdirAll(backupDir, 0755); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "No se pudo crear carpeta de backups"})
	}

	if files, err := os.ReadDir(backupDir); err == nil {
		for _, file := range files {
			if !file.IsDir() {
				fPath := filepath.Join(backupDir, file.Name())
				if info, err := os.Stat(fPath); err == nil {
					if time.Since(info.ModTime()).Hours() > 1.0 {
						_ = os.Remove(fPath)
					}
				}
			}
		}
	}

	ext := ".sql.gz"
	if runtime.GOOS == "windows" {
		ext = ".sql"
	}
	filename := fmt.Sprintf("backup_%s_%s%s", requestData.AppKey, time.Now().Format("20060102_150405"), ext)
	filePath, ok := resolveSafeBackupPath(filename)
	if !ok {
		return c.Status(400).JSON(fiber.Map{"error": "Nombre de archivo de respaldo inválido"})
	}

	go func() {
		log.Printf("Backup Go: Iniciando respaldo para %s en background...", filename)

		dbURL := config.Envs.DBURL
		pgDumpCmd := "pg_dump"
		if config.Envs.BackupPgDumpPath != "" {
			pgDumpCmd = config.Envs.BackupPgDumpPath
		}

		outFile, err := os.Create(filePath)
		if err != nil {
			errStr := fmt.Sprintf("Error al crear archivo de backup en disco: %v", err)
			log.Printf("Backup Go: %s", errStr)
			sendCallbackToMother(requestData.CallbackURL, requestData.AppKey, filename, "failed", requestData.UserID, errStr, nil)
			return
		}

		var stderr bytes.Buffer
		cmd := exec.Command(pgDumpCmd, "--dbname="+dbURL)
		cmd.Stderr = &stderr

		var runErr error
		if runtime.GOOS == "windows" {
			cmd.Stdout = outFile
			runErr = cmd.Run()
			_ = outFile.Close()
		} else {
			gzWriter := gzip.NewWriter(outFile)
			cmd.Stdout = gzWriter
			runErr = cmd.Run()
			gzCloseErr := gzWriter.Close()
			fileCloseErr := outFile.Close()
			if runErr == nil && gzCloseErr != nil {
				runErr = gzCloseErr
			}
			if runErr == nil && fileCloseErr != nil {
				runErr = fileCloseErr
			}
		}

		if runErr != nil {
			_ = os.Remove(filePath)
			errStr := fmt.Sprintf("Error al ejecutar pg_dump: %v. Stderr: %s", runErr, stderr.String())
			log.Printf("Backup Go: %s", errStr)
			sendCallbackToMother(requestData.CallbackURL, requestData.AppKey, filename, "failed", requestData.UserID, errStr, nil)
			return
		}

		info, err := os.Stat(filePath)
		if err != nil || info.Size() == 0 {
			_ = os.Remove(filePath)
			errStr := "Archivo de backup no fue creado o está vacío."
			log.Printf("Backup Go: %s", errStr)
			sendCallbackToMother(requestData.CallbackURL, requestData.AppKey, filename, "failed", requestData.UserID, errStr, nil)
			return
		}

		log.Printf("Backup Go: Respaldo completado exitosamente: %s", filename)
		fileSize := info.Size()
		sendCallbackToMother(requestData.CallbackURL, requestData.AppKey, filename, "success", requestData.UserID, "", &fileSize)
	}()

	return c.Status(202).JSON(fiber.Map{
		"status":  "success",
		"message": "Proceso de respaldo iniciado asíncronamente en la hija (Go).",
	})
}

// DownloadBackupHandler sirve el archivo
// GET /api/internal/download-backup
func DownloadBackupHandler(c *fiber.Ctx) error {
	token := strings.TrimSpace(config.Envs.BackupMadreToken)
	if token == "" {
		return c.Status(500).JSON(fiber.Map{"error": "BACKUP_MADRE_TOKEN no configurado"})
	}

	filename := c.Query("file")
	timestampStr := c.Query("timestamp")
	signature := c.Query("signature")

	timestamp, err := strconv.ParseInt(timestampStr, 10, 64)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Timestamp inválido"})
	}

	if mathAbs(time.Now().Unix()-timestamp) > 900 {
		return c.Status(403).JSON(fiber.Map{"error": "El enlace ha expirado"})
	}

	payloadStr := fmt.Sprintf(`{"file":"%s","timestamp":%d}`, filename, timestamp)

	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte(fmt.Sprintf("%d%s", timestamp, payloadStr)))
	expectedSignature := hex.EncodeToString(mac.Sum(nil))

	if !hmac.Equal([]byte(expectedSignature), []byte(signature)) {
		log.Println("Backup Go: Intento de descarga con firma inválida.")
		return c.Status(401).JSON(fiber.Map{"error": "Firma de descarga inválida"})
	}

	filePath, ok := resolveSafeBackupPath(filename)
	if !ok {
		return c.Status(400).JSON(fiber.Map{"error": "Nombre de archivo inválido"})
	}

	if _, err := os.Stat(filePath); os.IsNotExist(err) {
		log.Printf("Backup Go: Archivo no encontrado: %s", filename)
		return c.Status(404).JSON(fiber.Map{"error": "El archivo ya no existe o ya fue descargado"})
	}

	log.Printf("Backup Go: Descargando archivo: %s", filename)
	return c.Download(filePath, filepath.Base(filePath))
}

// DeleteBackupHandler borra el archivo físico a petición de la Madre
// DELETE /api/internal/backup
func DeleteBackupHandler(c *fiber.Ctx) error {
	token := strings.TrimSpace(config.Envs.BackupMadreToken)
	if token == "" {
		return c.Status(500).JSON(fiber.Map{"error": "BACKUP_MADRE_TOKEN no configurado"})
	}

	signature := c.Get("X-Signature")
	timestampStr := c.Get("X-Timestamp")

	timestamp, err := strconv.ParseInt(timestampStr, 10, 64)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Timestamp inválido"})
	}

	if mathAbs(time.Now().Unix()-timestamp) > 300 {
		return c.Status(403).JSON(fiber.Map{"error": "Petición expirada"})
	}

	bodyBytes := c.Body()

	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte(fmt.Sprintf("%d%s", timestamp, string(bodyBytes))))
	expectedSignature := hex.EncodeToString(mac.Sum(nil))

	if !hmac.Equal([]byte(expectedSignature), []byte(signature)) {
		log.Println("Backup Go: Firma de borrado inválida recibida de la Madre.")
		return c.Status(401).JSON(fiber.Map{"error": "Firma no coincide o no autorizada"})
	}

	var requestData struct {
		File string `json:"file"`
	}

	if err := json.Unmarshal(bodyBytes, &requestData); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Payload inválido"})
	}

	filePath, ok := resolveSafeBackupPath(requestData.File)
	if !ok {
		return c.Status(400).JSON(fiber.Map{"error": "Nombre de archivo inválido"})
	}

	if _, err := os.Stat(filePath); os.IsNotExist(err) {
		log.Printf("Backup Go: Archivo no encontrado para borrar: %s", requestData.File)
		return c.Status(404).JSON(fiber.Map{"error": "El archivo no existe"})
	}

	if err := os.Remove(filePath); err != nil {
		log.Printf("Backup Go: Error al borrar archivo %s: %v", requestData.File, err)
		return c.Status(500).JSON(fiber.Map{"error": "No se pudo borrar el archivo"})
	}

	log.Printf("Backup Go: Archivo borrado exitosamente a petición de la Madre: %s", requestData.File)
	return c.JSON(fiber.Map{
		"status":  "success",
		"message": "Archivo eliminado correctamente.",
	})
}

func mathAbs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func sendCallbackToMother(callbackURL string, appKey string, filename string, status string, userID int, errStr string, size *int64) {
	token := strings.TrimSpace(config.Envs.BackupMadreToken)
	timestamp := time.Now().Unix()

	type CallbackPayload struct {
		AppKey    string  `json:"app_key"`
		File      string  `json:"file"`
		Status    string  `json:"status"`
		UserID    int     `json:"user_id"`
		Timestamp int64   `json:"timestamp"`
		Error     *string `json:"error"`
		Size      *int64  `json:"size,omitempty"`
	}

	var errorVal *string
	if errStr != "" {
		errorVal = &errStr
	}

	payload := CallbackPayload{
		AppKey:    appKey,
		File:      filename,
		Status:    status,
		UserID:    userID,
		Timestamp: timestamp,
		Error:     errorVal,
		Size:      size,
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		log.Printf("Backup Go Callback: Error al codificar JSON: %v", err)
		return
	}

	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte(fmt.Sprintf("%d%s", timestamp, string(bodyBytes))))
	signature := hex.EncodeToString(mac.Sum(nil))

	req, err := http.NewRequest("POST", callbackURL, bytes.NewBuffer(bodyBytes))
	if err != nil {
		log.Printf("Backup Go Callback: Error al crear request: %v", err)
		return
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Signature", signature)
	req.Header.Set("X-Timestamp", fmt.Sprintf("%d", timestamp))

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("Backup Go Callback: Error al enviar POST a la Madre: %v", err)
		return
	}
	defer resp.Body.Close()

	log.Printf("Backup Go Callback: Respuesta de la Madre recibida: %d", resp.StatusCode)
}
