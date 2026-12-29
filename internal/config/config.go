package config

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

type Config struct {
	Port               string
	AppEnv             string
	DBDriver           string
	DBURL              string
	MotherAPIURL       string
	MotherClientID     string
	MotherRedirectURI  string
	FrontendURL        string
	AllowedOrigins     string
	OAuthPublicKeyPath string
	SSOCookiePrefix    string
	SSOCookieSecret    string
	GCSProjectID       string
	GCSBucketName      string
	GCSKeyFile         string
	BackupMadreToken   string
	BackupPgDumpPath   string
	GCSPathPrefix      string
}

var Envs *Config

func LoadConfig() {
	loadEnvFile(".env")

	Envs = &Config{
		Port:               getEnv("PORT", "8001"),
		AppEnv:             getEnv("APP_ENV", "local"),
		DBDriver:           strings.ToLower(getEnv("DB_DRIVER", "")),
		DBURL:              getEnv("DATABASE_URL", ""),
		MotherAPIURL:       strings.TrimRight(getEnv("APP_MADRE_URL", "http://localhost:8000"), "/"),
		MotherClientID:     getEnv("APP_MADRE_CLIENT_ID", ""),
		MotherRedirectURI:  getEnv("APP_MADRE_REDIRECT_URI", ""),
		FrontendURL:        strings.TrimRight(getEnv("APP_URL_FRONTEND", "http://localhost:5190"), "/"),
		AllowedOrigins:     getEnv("ALLOWED_ORIGINS", "http://localhost:5190"),
		OAuthPublicKeyPath: getEnv("OAUTH_PUBLIC_KEY_PATH", "./keys/oauth-public.key"),
		SSOCookiePrefix:    getEnv("SSO_COOKIE_PREFIX", "hum_"),
		SSOCookieSecret:    getEnv("SSO_COOKIE_SECRET", ""),
		GCSProjectID:       getEnv("GCS_PROJECT_ID", ""),
		GCSBucketName:      getEnv("GCS_BUCKET_NAME", ""),
		GCSKeyFile:         getEnv("GCS_KEY_FILE", ""),
		BackupMadreToken:   getEnv("BACKUP_MADRE_TOKEN", ""),
		BackupPgDumpPath:   getEnv("BACKUP_PG_DUMP_PATH", "pg_dump"),
		GCSPathPrefix:      getEnv("GCS_PATH_PREFIX", "App_Documentos"),
	}

	if Envs.DBURL == "" {
		fmt.Println("Warning: DATABASE_URL not set in .env")
	}
	if len(strings.TrimSpace(Envs.SSOCookieSecret)) < 16 {
		fmt.Println("Warning: SSO_COOKIE_SECRET not set or too short (< 16 chars) in .env")
	}
}

func getEnv(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	return fallback
}

func loadEnvFile(filename string) {
	file, err := os.Open(filename)
	if err != nil {
		return
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(strings.TrimSpace(line), "#") || strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			key := strings.TrimSpace(parts[0])
			value := strings.TrimSpace(parts[1])
			value = strings.Trim(value, `"'`)
			os.Setenv(key, value)
		}
	}
}

func (c *Config) GetMySQLDSN() string {
	dsn := c.DBURL

	if strings.HasPrefix(dsn, "mysql://") {
		trimmed := strings.TrimPrefix(dsn, "mysql://")
		parts := strings.Split(trimmed, "@")
		if len(parts) == 2 {
			creds := parts[0]
			hostDB := parts[1]
			hostDBParts := strings.SplitN(hostDB, "/", 2)
			if len(hostDBParts) == 2 {
				host := hostDBParts[0]
				dbWithParams := hostDBParts[1]
				return fmt.Sprintf("%s@tcp(%s)/%s", creds, host, dbWithParams)
			}
		}
	}

	if strings.Contains(dsn, "mysql+pymysql://") {
		dsn = strings.Replace(dsn, "mysql+pymysql://", "", 1)
		parts := strings.Split(dsn, "@")
		if len(parts) == 2 {
			creds := parts[0]
			hostDB := parts[1]
			hostDBParts := strings.Split(hostDB, "/")
			if len(hostDBParts) == 2 {
				host := hostDBParts[0]
				db := hostDBParts[1]
				return fmt.Sprintf("%s@tcp(%s)/%s?charset=utf8mb4&parseTime=True&loc=Local", creds, host, db)
			}
		}
	}
	return dsn
}

func (c *Config) GetPostgresDSN() string {
	dsn := c.DBURL
	if strings.HasPrefix(dsn, "postgres+psycopg2://") {
		return strings.Replace(dsn, "postgres+psycopg2://", "postgres://", 1)
	}
	return dsn
}
