package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"strings"

	"github.com/DevSoft-RECO/backend-creditos-go/internal/config"
	"github.com/gofiber/fiber/v2"
)

// SSOCookieName devuelve el nombre prefijado de la cookie HttpOnly (ej. "hum_sso_token").
func SSOCookieName() string {
	return config.Envs.SSOCookiePrefix + "sso_token"
}

// XSRFCookieName devuelve el nombre prefijado de la cookie CSRF (ej. "hum_xsrf_token").
func XSRFCookieName() string {
	return config.Envs.SSOCookiePrefix + "xsrf_token"
}

func deriveAESKey() ([]byte, error) {
	secret := strings.TrimSpace(config.Envs.SSOCookieSecret)
	if len(secret) < 16 {
		return nil, errors.New("SSO_COOKIE_SECRET no configurado o demasiado corto (mínimo 16 caracteres)")
	}
	sum := sha256.Sum256([]byte(secret))
	return sum[:], nil
}

// EncryptCookieValue cifra un texto plano con AES-256-GCM y lo codifica en base64 URL-safe.
func EncryptCookieValue(plaintext string) (string, error) {
	key, err := deriveAESKey()
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ciphertext := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.RawURLEncoding.EncodeToString(ciphertext), nil
}

// DecryptCookieValue descifra una cookie cifrada con EncryptCookieValue.
func DecryptCookieValue(encoded string) (string, error) {
	key, err := deriveAESKey()
	if err != nil {
		return "", err
	}
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(data) < gcm.NonceSize() {
		return "", errors.New("cookie cifrada inválida")
	}
	nonce, ciphertext := data[:gcm.NonceSize()], data[gcm.NonceSize():]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}

// GenerateRandomToken genera un token criptográficamente seguro en base64 URL-safe.
func GenerateRandomToken(byteLen int) (string, error) {
	b := make([]byte, byteLen)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ExtractToken obtiene el JWT desde la cookie HttpOnly cifrada (prioridad) o desde el header Authorization Bearer (fallback).
func ExtractToken(c *fiber.Ctx) (string, bool, error) {
	if rawCookie := strings.TrimSpace(c.Cookies(SSOCookieName())); rawCookie != "" {
		decrypted, err := DecryptCookieValue(rawCookie)
		if err != nil {
			return "", true, err
		}
		return strings.TrimSpace(decrypted), true, nil
	}

	rawAuth := strings.TrimSpace(c.Get("Authorization"))
	if rawAuth != "" {
		token := strings.TrimSpace(strings.TrimPrefix(rawAuth, "Bearer "))
		token = strings.TrimSpace(strings.TrimPrefix(token, "bearer "))
		if token != "" {
			return token, false, nil
		}
	}

	return "", false, errors.New("no se proporcionó token")
}

// IsSecureCookie determina si las cookies deben llevar el flag Secure.
func IsSecureCookie() bool {
	return strings.EqualFold(config.Envs.AppEnv, "production") ||
		strings.HasPrefix(strings.ToLower(config.Envs.FrontendURL), "https://")
}
