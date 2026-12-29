package middleware

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/DevSoft-RECO/backend-creditos-go/internal/auth"
	"github.com/DevSoft-RECO/backend-creditos-go/internal/db"
	"github.com/DevSoft-RECO/backend-creditos-go/internal/models"
	"github.com/gofiber/fiber/v2"
)

// AuthRequired valida cookie HttpOnly cifrada (o fallback Bearer), verifica Double-Submit CSRF
// en métodos mutables y exige acceso global a HUM (Super Admin o permiso app_documentos).
func AuthRequired(c *fiber.Ctx) error {
	token, fromCookie, err := auth.ExtractToken(c)
	if err != nil || token == "" {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"detail": "No se proporcionó token"})
	}

	claims, err := auth.VerifyToken(token)
	if err != nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"detail": "Token inválido o expirado"})
	}

	if fromCookie && isStateChangingMethod(c.Method()) {
		xsrfCookie := strings.TrimSpace(c.Cookies(auth.XSRFCookieName()))
		xsrfHeader := strings.TrimSpace(c.Get("X-XSRF-TOKEN"))
		if xsrfCookie == "" || xsrfHeader == "" ||
			subtle.ConstantTimeCompare([]byte(xsrfCookie), []byte(xsrfHeader)) != 1 {
			return c.Status(419).JSON(fiber.Map{"detail": "Token CSRF inválido o faltante"})
		}
	}

	sub := fmt.Sprintf("%v", claims["sub"])
	userID, _ := strconv.Atoi(sub)
	if userID > 0 {
		var usuario models.Usuario
		if db.DB.First(&usuario, userID).Error == nil {
			if !HasGlobalHUMAccess(usuario.Roles, usuario.Permissions) {
				return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
					"detail": "Acceso denegado: no cuentas con permisos para el Gestor Documental (HUM).",
				})
			}
		}
	}

	// Mantener userClaims para compatibilidad con RequirePermission y handlers existentes
	c.Locals("userClaims", claims)
	c.Locals("sso_token", token)
	c.Locals("user_id", userID)

	return c.Next()
}

// HasGlobalHUMAccess verifica si el usuario tiene rol Super Admin o permiso app_documentos.
func HasGlobalHUMAccess(rolesJSON, permsJSON *string) bool {
	if containsInJSONArray(rolesJSON, "Super Admin") {
		return true
	}
	if containsInJSONArray(permsJSON, "app_documentos") {
		return true
	}
	return false
}

func containsInJSONArray(raw *string, target string) bool {
	if raw == nil || *raw == "" {
		return false
	}
	var list []string
	if err := json.Unmarshal([]byte(*raw), &list); err != nil {
		return false
	}
	for _, item := range list {
		if strings.EqualFold(strings.TrimSpace(item), target) {
			return true
		}
	}
	return false
}

func isStateChangingMethod(method string) bool {
	switch method {
	case fiber.MethodPost, fiber.MethodPut, fiber.MethodPatch, fiber.MethodDelete:
		return true
	default:
		return false
	}
}
