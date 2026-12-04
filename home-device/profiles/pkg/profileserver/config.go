// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 The Artificer of Ciphers, LLC

package profileserver

import (
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/darkpipe/darkpipe/profiles/pkg/apppassword"
)

// Config holds all configuration for the profile server and its monitoring loops.
type Config struct {
	Domain                string
	Hostname              string
	PublicBaseURL         string
	CalDAVURL             string
	CardDAVURL            string
	CalDAVPort            int
	CardDAVPort           int
	AdminUser             string
	AdminPass             string
	Port                  string
	MailServerType        string
	MailServerHost        string
	AppPasswordStorePath  string
	Stalwart              apppassword.StalwartConfig
	MonitorCertPaths      []string
	MonitorHealthcheckURL string
	MonitorLogPath        string
	MonitorAlertEmail     string
	MonitorAlertFrom      string
	MonitorSMTPAddr       string
	MonitorWebhookURL     string
	MonitorCLIAlertPath   string
	MonitorTunnel         bool
	DebugLogging          bool
	AlertInterval         time.Duration
}

// LoadConfigFromEnv loads profile server configuration from environment variables.
func LoadConfigFromEnv() Config {
	mailServerType := getEnv("MAIL_SERVER_TYPE", "stalwart")
	hostname := getEnv("MAIL_HOSTNAME", "mail.example.com")
	publicBaseURL := normalizePublicBaseURL(os.Getenv("PUBLIC_BASE_URL"), os.Getenv("WEBMAIL_DOMAIN"))
	calDAVURL := getEnv("CALDAV_URL", "")
	cardDAVURL := getEnv("CARDDAV_URL", "")

	if mailServerType == "stalwart" {
		davBase := publicBaseURL
		if davBase == "" && hostname != "" {
			davBase = "https://" + hostname
		}
		if davBase != "" {
			if calDAVURL == "" {
				calDAVURL = davBase + "/dav/cal"
			}
			if cardDAVURL == "" {
				cardDAVURL = davBase + "/dav/card"
			}
		}
	}

	return Config{
		Domain:                getEnv("MAIL_DOMAIN", "example.com"),
		Hostname:              hostname,
		PublicBaseURL:         publicBaseURL,
		CalDAVURL:             calDAVURL,
		CardDAVURL:            cardDAVURL,
		CalDAVPort:            getEnvInt("CALDAV_PORT", 443),
		CardDAVPort:           getEnvInt("CARDDAV_PORT", 443),
		AdminUser:             getEnv("ADMIN_USER", "admin"),
		AdminPass:             getEnv("ADMIN_PASSWORD", ""),
		Port:                  getEnv("PROFILE_SERVER_PORT", "8090"),
		MailServerType:        mailServerType,
		MailServerHost:        resolveMailServerHost(os.Getenv("MAIL_SERVER_HOST"), mailServerType),
		AppPasswordStorePath:  getEnv("APP_PASSWORD_STORE_PATH", "/data/app-passwords.json"),
		Stalwart:              apppassword.LoadStalwartConfigFromEnv(),
		MonitorCertPaths:      splitEnvList(os.Getenv("MONITOR_CERT_PATHS")),
		MonitorHealthcheckURL: os.Getenv("MONITOR_HEALTHCHECK_URL"),
		MonitorLogPath:        getEnv("MONITOR_LOG_PATH", "/var/log/mail.log"),
		MonitorAlertEmail:     os.Getenv("MONITOR_ALERT_EMAIL"),
		MonitorAlertFrom:      getEnv("MONITOR_ALERT_FROM", "darkpipe@localhost"),
		MonitorSMTPAddr:       getEnv("MONITOR_SMTP_ADDR", "localhost:25"),
		MonitorWebhookURL:     os.Getenv("MONITOR_WEBHOOK_URL"),
		MonitorCLIAlertPath:   getEnv("MONITOR_CLI_ALERT_PATH", "/data/monitoring/cli-alerts.json"),
		MonitorTunnel:         isTunnelConfigured(),
		DebugLogging:          strings.EqualFold(os.Getenv("PROFILE_DEBUG"), "true"),
		AlertInterval:         5 * time.Minute,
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

func isTunnelConfigured() bool {
	return os.Getenv("WG_DEVICE_NAME") != "" ||
		os.Getenv("MTLS_SERVER") != "" ||
		os.Getenv("TRANSPORT_TYPE") != ""
}

func splitEnvList(value string) []string {
	if value == "" {
		return nil
	}
	return strings.Split(value, ",")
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

func normalizePublicBaseURL(publicBaseURL, webmailDomain string) string {
	raw := strings.TrimSpace(publicBaseURL)
	if raw == "" {
		raw = strings.TrimSpace(webmailDomain)
	}
	if raw == "" {
		return ""
	}
	raw = strings.TrimRight(raw, "/")
	if !strings.Contains(raw, "://") {
		return "https://" + raw
	}
	return raw
}
