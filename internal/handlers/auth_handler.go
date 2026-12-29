package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/DevSoft-RECO/backend-creditos-go/internal/auth"
	"github.com/DevSoft-RECO/backend-creditos-go/internal/config"
	"github.com/DevSoft-RECO/backend-creditos-go/internal/db"
	"github.com/DevSoft-RECO/backend-creditos-go/internal/models"
	"github.com/gofiber/fiber/v2"
)

var ssoHTTPClient = &http.Client{
	Timeout: 15 * time.Second,
}

func hasGlobalHUMAccess(roles, permissions []string) bool {
	for _, r := range roles {
		if strings.EqualFold(strings.TrimSpace(r), "Super Admin") {
			return true
		}
	}
	for _, p := range permissions {
		if strings.EqualFold(strings.TrimSpace(p), "app_documentos") {
			return true
		}
	}
	return false
}

func setSessionCookies(c *fiber.Ctx, accessToken string, expiresIn int) error {
	encryptedToken, err := auth.EncryptCookieValue(accessToken)
	if err != nil {
		return err
	}
	xsrfToken, err := auth.GenerateRandomToken(32)
	if err != nil {
		return err
	}

	if expiresIn <= 0 {
		expiresIn = 8 * 3600
	}
	expiresAt := time.Now().Add(time.Duration(expiresIn) * time.Second)
	secure := auth.IsSecureCookie()

	c.Cookie(&fiber.Cookie{
		Name:     auth.SSOCookieName(),
		Value:    encryptedToken,
		Path:     "/",
		Expires:  expiresAt,
		MaxAge:   expiresIn,
		HTTPOnly: true,
		Secure:   secure,
		SameSite: "Lax",
	})

	c.Cookie(&fiber.Cookie{
		Name:     auth.XSRFCookieName(),
		Value:    xsrfToken,
		Path:     "/",
		Expires:  expiresAt,
		MaxAge:   expiresIn,
		HTTPOnly: false,
		Secure:   secure,
		SameSite: "Lax",
	})

	return nil
}

func clearSessionCookies(c *fiber.Ctx) {
	secure := auth.IsSecureCookie()
	expired := time.Now().Add(-1 * time.Hour)

	c.Cookie(&fiber.Cookie{
		Name:     auth.SSOCookieName(),
		Value:    "",
		Path:     "/",
		Expires:  expired,
		MaxAge:   -1,
		HTTPOnly: true,
		Secure:   secure,
		SameSite: "Lax",
	})
	c.Cookie(&fiber.Cookie{
		Name:     auth.XSRFCookieName(),
		Value:    "",
		Path:     "/",
		Expires:  expired,
		MaxAge:   -1,
		HTTPOnly: false,
		Secure:   secure,
		SameSite: "Lax",
	})
}

func ensureXSRFCookie(c *fiber.Ctx) {
	if strings.TrimSpace(c.Cookies(auth.XSRFCookieName())) != "" {
		return
	}
	if xsrfToken, err := auth.GenerateRandomToken(32); err == nil {
		c.Cookie(&fiber.Cookie{
			Name:     auth.XSRFCookieName(),
			Value:    xsrfToken,
			Path:     "/",
			Expires:  time.Now().Add(8 * time.Hour),
			MaxAge:   8 * 3600,
			HTTPOnly: false,
			Secure:   auth.IsSecureCookie(),
			SameSite: "Lax",
		})
	}
}

// SSOExchangeHandler canjea el código PKCE server-to-server con la App Madre y emite cookies HttpOnly + XSRF.
// POST /api/sso/exchange
func SSOExchangeHandler(c *fiber.Ctx) error {
	var body struct {
		Code         string `json:"code"`
		CodeVerifier string `json:"code_verifier"`
		RedirectURI  string `json:"redirect_uri"`
	}
	if err := c.BodyParser(&body); err != nil || strings.TrimSpace(body.Code) == "" || strings.TrimSpace(body.CodeVerifier) == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"detail": "Parámetros PKCE incompletos"})
	}

	clientID := strings.TrimSpace(config.Envs.MotherClientID)
	redirectURI := strings.TrimSpace(config.Envs.MotherRedirectURI)
	if redirectURI == "" {
		redirectURI = strings.TrimSpace(body.RedirectURI)
	}
	if clientID == "" || redirectURI == "" {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"detail": "Configuración SSO del servidor incompleta"})
	}

	payload, _ := json.Marshal(map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     clientID,
		"redirect_uri":  redirectURI,
		"code_verifier": body.CodeVerifier,
		"code":          body.Code,
	})

	req, err := http.NewRequest("POST", fmt.Sprintf("%s/oauth/token", config.Envs.MotherAPIURL), bytes.NewBuffer(payload))
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"detail": "No se pudo construir solicitud a la App Madre"})
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := ssoHTTPClient.Do(req)
	if err != nil {
		return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{"detail": "Error de comunicación con la App Madre"})
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"detail": "No se pudo canjear el código de autorización"})
	}

	var tokenResp struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(respBytes, &tokenResp); err != nil || tokenResp.AccessToken == "" {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"detail": "Respuesta de token inválida desde la App Madre"})
	}

	if _, err := auth.VerifyToken(tokenResp.AccessToken); err != nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"detail": "El token emitido no pasó verificación criptográfica"})
	}

	if err := setSessionCookies(c, tokenResp.AccessToken, tokenResp.ExpiresIn); err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"detail": "Error cifrando cookie de sesión"})
	}

	return c.JSON(fiber.Map{"authenticated": true})
}

// SSOLogoutHandler limpia las cookies locales de HUM sin cerrar sesión en la App Madre.
// POST /api/sso/logout
func SSOLogoutHandler(c *fiber.Ctx) error {
	clearSessionCookies(c)
	return c.JSON(fiber.Map{"logged_out": true})
}

// BroadcastingAuthHandler actúa como proxy autenticado hacia /api/broadcasting/auth de la App Madre.
// POST /api/broadcasting/auth
func BroadcastingAuthHandler(c *fiber.Ctx) error {
	token, _, err := auth.ExtractToken(c)
	if err != nil || token == "" {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"detail": "No autenticado"})
	}

	req, err := http.NewRequest("POST", fmt.Sprintf("%s/api/broadcasting/auth", config.Envs.MotherAPIURL), bytes.NewBuffer(c.Body()))
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"detail": "Error preparando autorización de canal"})
	}
	contentType := c.Get("Content-Type")
	if contentType == "" {
		contentType = "application/json"
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := ssoHTTPClient.Do(req)
	if err != nil {
		return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{"detail": "Error contactando al servidor de sockets"})
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	c.Set("Content-Type", "application/json")
	return c.Status(resp.StatusCode).Send(respBody)
}

// SSOHeartbeatHandler reenvía el heartbeat de renovación de sesión hacia la App Madre.
// POST /api/sso/heartbeat
func SSOHeartbeatHandler(c *fiber.Ctx) error {
	token, _, err := auth.ExtractToken(c)
	if err != nil || token == "" {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"detail": "No autenticado"})
	}

	req, err := http.NewRequest("POST", fmt.Sprintf("%s/api/sso/heartbeat", config.Envs.MotherAPIURL), bytes.NewBuffer(c.Body()))
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"detail": "Error preparando heartbeat"})
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := ssoHTTPClient.Do(req)
	if err != nil {
		return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{"detail": "Error contactando a la App Madre"})
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	c.Set("Content-Type", "application/json")
	return c.Status(resp.StatusCode).Send(respBody)
}

func MeHandler(c *fiber.Ctx) error {
	token, fromCookie, err := auth.ExtractToken(c)
	if err != nil || token == "" {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"detail": "No se proporcionó token"})
	}

	claims, err := auth.VerifyToken(token)
	if err != nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"detail": "Token inválido o expirado"})
	}

	if fromCookie {
		ensureXSRFCookie(c)
	}

	sub := fmt.Sprintf("%v", claims["sub"])
	userID, _ := strconv.Atoi(sub)
	jti := fmt.Sprintf("%v", claims["jti"])
	force := c.Query("force") == "true"

	var usuario models.Usuario
	result := db.DB.First(&usuario, userID)

	// Local Cache Strategy
	if !force && result.Error == nil && usuario.JTI != nil && *usuario.JTI == jti {
		roles := parseJSONArray(usuario.Roles)
		perms := parseJSONArray(usuario.Permissions)

		if !hasGlobalHUMAccess(roles, perms) {
			clearSessionCookies(c)
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"detail": "Acceso denegado: no cuentas con permisos para el Gestor Documental (HUM).",
			})
		}

		var agencia models.Agencia
		agenciaNombre := ""
		if usuario.IDAgencia != nil {
			if db.DB.First(&agencia, *usuario.IDAgencia).Error == nil {
				agenciaNombre = agencia.Nombre
			}
		}

		return c.JSON(fiber.Map{
			"logged_in":   true,
			"id":          userID,
			"user_id":     sub,
			"email":       usuario.Email,
			"name":        usuario.Name,
			"username":    usuario.Username,
			"id_agencia":  usuario.IDAgencia,
			"id_puesto":   usuario.IDPuesto,
			"agencia":     agenciaNombre,
			"avatar":      usuario.Avatar,
			"telefono":    usuario.Telefono,
			"roles":       roles,
			"permissions": perms,
			"_source":     "cache",
		})
	}

	// Fetch from Mother App
	motherData, err := auth.FetchUserDataFromMother("Bearer " + token)
	if err != nil {
		return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
			"logged_in": true,
			"id":        userID,
			"user_id":   sub,
			"_warning":  "No se pudo contactar a la App Madre. Perfil parcial.",
		})
	}

	// Normalize roles and permissions
	roles := normalizeList(motherData.Roles)
	permissions := normalizePermissions(motherData.PermissionsDetailed, "app_documentos")

	if !hasGlobalHUMAccess(roles, permissions) {
		clearSessionCookies(c)
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"detail": "Acceso denegado: no cuentas con permisos para el Gestor Documental (HUM).",
		})
	}

	// Upsert Agency
	if motherData.Agencia.ID != 0 {
		ag := models.Agencia{
			ID:        motherData.Agencia.ID,
			Nombre:    motherData.Agencia.Nombre,
			Codigo:    motherData.Agencia.Codigo,
			CodigoT24: motherData.Agencia.CodigoT24,
			Direccion: motherData.Agencia.Direccion,
		}
		db.DB.Save(&ag)
	}

	// Upsert User
	rolesJSON, _ := json.Marshal(roles)
	permsJSON, _ := json.Marshal(permissions)

	rolesStr := string(rolesJSON)
	permsStr := string(permsJSON)

	usuarioUpdate := models.Usuario{
		ID:          userID,
		Name:        &motherData.Name,
		Username:    &motherData.Username,
		Email:       &motherData.Email,
		Telefono:    &motherData.Telefono,
		IDAgencia:   motherData.IDAgencia,
		Avatar:      &motherData.Avatar,
		JTI:         &jti,
		Roles:       &rolesStr,
		Permissions: &permsStr,
	}

	// Sincronización Pasiva del Puesto
	if motherData.Puesto.Nombre != "" {
		var puestoLocal models.Puesto
		if motherData.Puesto.ID > 0 {
			puestoLocal = models.Puesto{ID: motherData.Puesto.ID, Nombre: motherData.Puesto.Nombre}
			db.DB.Save(&puestoLocal)
		} else {
			db.DB.Where("nombre = ?", motherData.Puesto.Nombre).FirstOrCreate(&puestoLocal, models.Puesto{Nombre: motherData.Puesto.Nombre})
		}
		usuarioUpdate.IDPuesto = &puestoLocal.ID
	} else {
		usuarioUpdate.IDPuesto = nil
	}

	db.DB.Save(&usuarioUpdate)

	return c.JSON(fiber.Map{
		"logged_in":   true,
		"id":          userID,
		"user_id":     sub,
		"email":       motherData.Email,
		"name":        motherData.Name,
		"username":    motherData.Username,
		"id_agencia":  motherData.IDAgencia,
		"id_puesto":   usuarioUpdate.IDPuesto,
		"agencia":     motherData.Agencia.Nombre,
		"avatar":      motherData.Avatar,
		"telefono":    motherData.Telefono,
		"roles":       roles,
		"permissions": permissions,
		"_source":     "madre",
	})
}

func parseJSONArray(s *string) []string {
	if s == nil {
		return []string{}
	}
	var res []string
	json.Unmarshal([]byte(*s), &res)
	return res
}

func normalizeList(raw interface{}) []string {
	var list []string
	switch v := raw.(type) {
	case []interface{}:
		for _, item := range v {
			if m, ok := item.(map[string]interface{}); ok {
				if name, ok := m["name"].(string); ok {
					list = append(list, name)
				}
			} else if s, ok := item.(string); ok {
				list = append(list, s)
			}
		}
	}
	return list
}

func normalizePermissions(raw interface{}, requiredCategory string) []string {
	var list []string
	switch v := raw.(type) {
	case []interface{}:
		for _, item := range v {
			if m, ok := item.(map[string]interface{}); ok {
				cat, catOk := m["category"].(string)
				if catOk && cat == requiredCategory {
					if name, ok := m["name"].(string); ok {
						list = append(list, name)
					}
				}
			} else if s, ok := item.(string); ok {
				list = append(list, s)
			}
		}
	}
	return list
}
