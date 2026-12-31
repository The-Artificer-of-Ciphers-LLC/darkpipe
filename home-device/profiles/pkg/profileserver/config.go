// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 The Artificer of Ciphers, LLC

package profileserver

import (
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/darkpipe/darkpipe/monitoring/runtime"
	"github.com/darkpipe/darkpipe/profiles/pkg/apppassword"
	"github.com/darkpipe/darkpipe/profiles/pkg/provisioning"
)

// Config holds all configuration for the profile server and its monitoring runtime.
type Config struct {
	Domain               string
	Hostname             string
	PublicBaseURL        string
	CalDAVURL            string
	CardDAVURL           string
	CalDAVPort           int
	CardDAVPort          int
	AdminUser            string
	AdminPass            string
	Port                 string
	MailServerType       string
	MailServerHost       string
	AppPasswordStorePath string
	Stalwart             apppassword.StalwartConfig
	DebugLogging         bool
	AlertInterval        time.Duration
	Monitor              runtime.Config
}

// LoadConfigFromEnv loads profile server configuration from environment variables.
func LoadConfigFromEnv() Config {
	mailServerType := getEnv("MAIL_SERVER_TYPE", "stalwart")
	hostname := getEnv("MAIL_HOSTNAME", "mail.example.com")
	publicBaseURL := provisioning.ResolvePublicBaseURL(os.Getenv("PUBLIC_BASE_URL"), os.Getenv("WEBMAIL_DOMAIN"))
	calDAVURL, cardDAVURL := provisioning.ResolveDAVURLs(
		mailServerType,
		publicBaseURL,
		hostname,
		getEnv("CALDAV_URL", ""),
		getEnv("CARDDAV_URL", ""),
	)
	mailServerHost := resolveMailServerHost(os.Getenv("MAIL_SERVER_HOST"), mailServerType)

	monCfg := runtime.LoadConfigFromEnv()
	monCfg.MailServerType = mailServerType
	monCfg.MailServerHost = mailServerHost
	monCfg.Hostname = hostname

	return Config{
		Domain:               getEnv("MAIL_DOMAIN", "example.com"),
		Hostname:             hostname,
		PublicBaseURL:        publicBaseURL,
		CalDAVURL:            calDAVURL,
		CardDAVURL:           cardDAVURL,
		CalDAVPort:           getEnvInt("CALDAV_PORT", 443),
		CardDAVPort:          getEnvInt("CARDDAV_PORT", 443),
		AdminUser:            getEnv("ADMIN_USER", "admin"),
		AdminPass:            getEnv("ADMIN_PASSWORD", ""),
		Port:                 getEnv("PROFILE_SERVER_PORT", "8090"),
		MailServerType:       mailServerType,
		MailServerHost:       mailServerHost,
		AppPasswordStorePath: getEnv("APP_PASSWORD_STORE_PATH", "/data/app-passwords.json"),
		Stalwart:             apppassword.LoadStalwartConfigFromEnv(),
		DebugLogging:         strings.EqualFold(os.Getenv("PROFILE_DEBUG"), "true"),
		AlertInterval:        monCfg.AlertInterval,
		Monitor:              monCfg,
	}
}

func resolveMailServerHost(host, mailServerType string) string {
	if host != "" {
		return host
	}
	switch mailServerType {
	case "stalwart", "maddy", "postfix-dovecot":
		return mailServerType
	case "dovecot":
		return "postfix-dovecot"
	default:
		return "localhost"
	}
}

func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

func getEnvInt(key string, defaultValue int) int {
	if value := os.Getenv(key); value != "" {
		if intVal, err := strconv.Atoi(value); err == nil {
			return intVal
		}
	}
	return defaultValue
}
