// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/darkpipe/darkpipe/monitoring/delivery"
	"github.com/darkpipe/darkpipe/profiles/pkg/apppassword"
)

func TestLoadProfileRuntimeConfig(t *testing.T) {
	t.Setenv("MAIL_DOMAIN", "example.com")
	t.Setenv("MAIL_HOSTNAME", "mail.example.com")
	t.Setenv("CALDAV_URL", "https://mail.example.com/caldav")
	t.Setenv("CARDDAV_URL", "https://mail.example.com/carddav")
	t.Setenv("CALDAV_PORT", "8443")
	t.Setenv("CARDDAV_PORT", "9443")
	t.Setenv("ADMIN_USER", "root")
	t.Setenv("ADMIN_PASSWORD", "secret")
	t.Setenv("PROFILE_SERVER_PORT", "9090")
	t.Setenv("MAIL_SERVER_TYPE", "maddy")
	t.Setenv("MAIL_SERVER_HOST", "mail-maddy")
	t.Setenv("APP_PASSWORD_STORE_PATH", "/tmp/app-passwords.json")
	t.Setenv("MONITOR_CERT_PATHS", "/certs/mail.pem,/certs/relay.pem")
	t.Setenv("MONITOR_HEALTHCHECK_URL", "https://hc.example.com/ping")
	t.Setenv("MONITOR_LOG_PATH", "/logs/mail.log")
	t.Setenv("MONITOR_ALERT_EMAIL", "alerts@example.com")
	t.Setenv("MONITOR_ALERT_FROM", "noreply@example.com")
	t.Setenv("MONITOR_SMTP_ADDR", "smtp.example.com:587")
	t.Setenv("MONITOR_WEBHOOK_URL", "https://hooks.example.com/alert")
	t.Setenv("MONITOR_CLI_ALERT_PATH", "/tmp/cli-alerts.json")
	t.Setenv("WG_DEVICE_NAME", "wg0")

	cfg := loadProfileRuntimeConfig()

	if cfg.Server.Domain != "example.com" {
		t.Fatalf("Domain = %q, want example.com", cfg.Server.Domain)
	}
	if cfg.Server.CalDAVPort != 8443 {
		t.Fatalf("CalDAVPort = %d, want 8443", cfg.Server.CalDAVPort)
	}
	if cfg.Server.CardDAVPort != 9443 {
		t.Fatalf("CardDAVPort = %d, want 9443", cfg.Server.CardDAVPort)
	}
	if cfg.Port != "9090" {
		t.Fatalf("Port = %q, want 9090", cfg.Port)
	}
	if cfg.MailServerType != "maddy" {
		t.Fatalf("MailServerType = %q, want maddy", cfg.MailServerType)
	}
	if cfg.MailServerHost != "mail-maddy" {
		t.Fatalf("MailServerHost = %q, want mail-maddy", cfg.MailServerHost)
	}
	wantCerts := []string{"/certs/mail.pem", "/certs/relay.pem"}
	if !reflect.DeepEqual(cfg.MonitorCertPaths, wantCerts) {
		t.Fatalf("MonitorCertPaths = %v, want %v", cfg.MonitorCertPaths, wantCerts)
	}
	if cfg.MonitorHealthcheckURL != "https://hc.example.com/ping" {
		t.Fatalf("MonitorHealthcheckURL = %q", cfg.MonitorHealthcheckURL)
	}
	if cfg.MonitorLogPath != "/logs/mail.log" {
		t.Fatalf("MonitorLogPath = %q, want /logs/mail.log", cfg.MonitorLogPath)
	}
	if cfg.MonitorAlertEmail != "alerts@example.com" {
		t.Fatalf("MonitorAlertEmail = %q, want alerts@example.com", cfg.MonitorAlertEmail)
	}
	if cfg.MonitorAlertFrom != "noreply@example.com" {
		t.Fatalf("MonitorAlertFrom = %q, want noreply@example.com", cfg.MonitorAlertFrom)
	}
	if cfg.MonitorSMTPAddr != "smtp.example.com:587" {
		t.Fatalf("MonitorSMTPAddr = %q, want smtp.example.com:587", cfg.MonitorSMTPAddr)
	}
	if cfg.MonitorWebhookURL != "https://hooks.example.com/alert" {
		t.Fatalf("MonitorWebhookURL = %q, want https://hooks.example.com/alert", cfg.MonitorWebhookURL)
	}
	if cfg.MonitorCLIAlertPath != "/tmp/cli-alerts.json" {
		t.Fatalf("MonitorCLIAlertPath = %q, want /tmp/cli-alerts.json", cfg.MonitorCLIAlertPath)
	}
	if !cfg.MonitorTunnel {
		t.Fatal("MonitorTunnel = false, want true when WG_DEVICE_NAME is set")
	}
}

func TestNewAppPasswordStore(t *testing.T) {
	tests := []struct {
		name           string
		mailServerType string
		passwdFile     string
		wantHashPrefix string
	}{
		{name: "stalwart", mailServerType: "stalwart"},
		{name: "dovecot", mailServerType: "dovecot", passwdFile: "dovecot-app-passwords", wantHashPrefix: "{BLF-CRYPT}"},
		{name: "maddy", mailServerType: "maddy", passwdFile: "maddy-app-passwords", wantHashPrefix: "{BCRYPT}"},
		{name: "postfix dovecot", mailServerType: "postfix-dovecot", passwdFile: "dovecot-app-passwords", wantHashPrefix: "{BLF-CRYPT}"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			storePath := filepath.Join(dir, "app-passwords.json")
			store, label, err := newAppPasswordStore(tt.mailServerType, storePath)
			if err != nil {
				t.Fatalf("newAppPasswordStore failed: %v", err)
			}
			if store == nil {
				t.Fatal("store should not be nil")
			}
			if label == "" {
				t.Fatal("label should not be empty")
			}

			if tt.passwdFile == "" {
				// Stalwart store without env credentials should fail with credential error on Create.
				if _, err := store.Create("alice@example.com", "iPhone", "AAAA-BBBB-CCCC-DDDD"); err == nil {
					t.Fatal("expected error when Stalwart credentials are not configured")
				}
				return
			}

			plain, err := apppassword.GenerateAppPassword()
			if err != nil {
				t.Fatalf("GenerateAppPassword failed: %v", err)
			}
			created, err := store.Create("alice@example.com", "iPhone", plain)
			if err != nil {
				t.Fatalf("Create failed: %v", err)
			}
			if _, err := os.Stat(storePath); err != nil {
				t.Fatalf("expected JSON store at %s: %v", storePath, err)
			}
			passwdData, err := os.ReadFile(filepath.Join(dir, tt.passwdFile))
			if err != nil {
				t.Fatalf("expected passwd file %s: %v", tt.passwdFile, err)
			}
			if !strings.Contains(string(passwdData), "alice@example.com:"+tt.wantHashPrefix+created.HashedPassword+"\n") {
				t.Fatalf("passwd file missing expected entry with prefix %s: %q", tt.wantHashPrefix, string(passwdData))
			}

			ok, err := store.Verify("alice@example.com", plain)
			if err != nil || !ok {
				t.Fatalf("Verify = (%v, %v), want (true, nil)", ok, err)
			}
			if err := store.Revoke(created.ID); err != nil {
				t.Fatalf("Revoke failed: %v", err)
			}
		})
	}
}

func TestNewAppPasswordStoreUnknownType(t *testing.T) {
	_, _, err := newAppPasswordStore("unknown", filepath.Join(t.TempDir(), "app-passwords.json"))
	if err == nil {
		t.Fatal("err = nil, want unknown mail server error")
	}
}

func TestNewProfileRuntimeRegistersRoutes(t *testing.T) {
	runtime, err := newProfileRuntime(testRuntimeConfig(t, "maddy"))
	if err != nil {
		t.Fatalf("newProfileRuntime failed: %v", err)
	}

	tests := []struct {
		name       string
		method     string
		path       string
		wantStatus int
	}{
		{name: "health", method: http.MethodGet, path: "/health", wantStatus: http.StatusOK},
		{name: "autoconfig", method: http.MethodGet, path: "/mail/config-v1.1.xml", wantStatus: http.StatusOK},
		{name: "well-known autoconfig", method: http.MethodGet, path: "/.well-known/autoconfig/mail/config-v1.1.xml", wantStatus: http.StatusOK},
		{name: "profile download", method: http.MethodGet, path: "/profile/download", wantStatus: http.StatusBadRequest},
		{name: "qr generate auth", method: http.MethodGet, path: "/qr/generate", wantStatus: http.StatusUnauthorized},
		{name: "device list auth", method: http.MethodGet, path: "/devices", wantStatus: http.StatusUnauthorized},
		{name: "status auth", method: http.MethodGet, path: "/status", wantStatus: http.StatusUnauthorized},
		{name: "status api auth", method: http.MethodGet, path: "/status/api", wantStatus: http.StatusUnauthorized},
		{name: "liveness", method: http.MethodGet, path: "/health/live", wantStatus: http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, nil)
			w := httptest.NewRecorder()

			runtime.server.Handler.ServeHTTP(w, req)

			if w.Code != tt.wantStatus {
				t.Fatalf("%s %s status = %d, want %d", tt.method, tt.path, w.Code, tt.wantStatus)
			}
		})
	}
}

func testRuntimeConfig(t *testing.T, mailServerType string) profileRuntimeConfig {
	t.Helper()
	return profileRuntimeConfig{
		Server: ServerConfig{
			Domain:      "example.com",
			Hostname:    "mail.example.com",
			CalDAVURL:   "https://mail.example.com/caldav",
			CardDAVURL:  "https://mail.example.com/carddav",
			CalDAVPort:  443,
			CardDAVPort: 443,
			AdminUser:   "admin",
			AdminPass:   "secret",
		},
		Port:                 "0",
		MailServerType:       mailServerType,
		AppPasswordStorePath: filepath.Join(t.TempDir(), "app-passwords.json"),
		MonitorLogPath:       filepath.Join(t.TempDir(), "mail.log"),
	}
}

func TestAlertWiringAndTunnelCheck(t *testing.T) {
	t.Setenv("MAIL_SERVER_TYPE", "stalwart")
	alertPath := filepath.Join(t.TempDir(), "cli-alerts.json")

	cfg := testRuntimeConfig(t, "stalwart")
	cfg.MonitorCLIAlertPath = alertPath
	cfg.MonitorTunnel = true

	rt, err := newProfileRuntime(cfg)
	if err != nil {
		t.Fatalf("newProfileRuntime failed: %v", err)
	}
	if rt.notifier == nil {
		t.Fatal("expected notifier to be initialized when MonitorCLIAlertPath is set")
	}

	// Readiness should include tunnel check when MonitorTunnel is true.
	req := httptest.NewRequest(http.MethodGet, "/health/ready", nil)
	w := httptest.NewRecorder()
	rt.server.Handler.ServeHTTP(w, req)

	var ready struct {
		Checks []struct {
			Name string `json:"name"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &ready); err != nil {
		t.Fatalf("unmarshal /health/ready failed: %v", err)
	}
	foundTunnel := false
	for _, c := range ready.Checks {
		if c.Name == "tunnel" {
			foundTunnel = true
			break
		}
	}
	if !foundTunnel {
		t.Fatalf("expected tunnel check in /health/ready, got %+v", ready.Checks)
	}

	// Trigger a delivery failure alert and verify it is written to cli-alerts.json.
	rt.deliveryTracker.Record(&delivery.LogEntry{Status: "bounced"})
	rt.deliveryTracker.Record(&delivery.LogEntry{Status: "bounced"})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		rt.runAlertLoop(ctx, 10*time.Millisecond)
		close(done)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(alertPath); err == nil && strings.Contains(string(data), "delivery_failure") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runAlertLoop did not exit cleanly on ctx.Done()")
	}

	data, err := os.ReadFile(alertPath)
	if err != nil {
		t.Fatalf("expected alert file at %s: %v", alertPath, err)
	}
	if !strings.Contains(string(data), "delivery_failure") {
		t.Fatalf("expected delivery_failure alert in %s, got %q", alertPath, string(data))
	}
	if !strings.Contains(string(data), "tunnel_down") {
		t.Fatalf("expected tunnel_down alert in %s, got %q", alertPath, string(data))
	}
}

func TestStatusRoutesRequireAuthAndRenderZeroCertNeutralFromEmbedFS(t *testing.T) {
	runtime, err := newProfileRuntime(testRuntimeConfig(t, "maddy"))
	if err != nil {
		t.Fatalf("newProfileRuntime failed: %v", err)
	}

	for _, path := range []string{"/status", "/status/api"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		runtime.server.Handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s with BasicAuth status = %d, want 200", path, w.Code)
		}
		if path == "/status" && !strings.Contains(w.Body.String(), "status-dot neutral") {
			t.Fatalf("GET /status with 0 certs should render status-dot neutral")
		}
	}
}

func TestLoadProfileRuntimeConfig_StalwartDAVAndPublicBaseURL(t *testing.T) {
	t.Setenv("MAIL_HOSTNAME", "mail.local")
	t.Setenv("WEBMAIL_DOMAIN", "webmail.example.com")
	t.Setenv("PUBLIC_BASE_URL", "")
	t.Setenv("MAIL_SERVER_TYPE", "")
	t.Setenv("CALDAV_URL", "")
	t.Setenv("CARDDAV_URL", "")

	cfg := loadProfileRuntimeConfig()
	if cfg.Server.PublicBaseURL != "https://webmail.example.com" {
		t.Fatalf("PublicBaseURL = %q, want https://webmail.example.com", cfg.Server.PublicBaseURL)
	}
	if cfg.Server.CalDAVURL != "https://webmail.example.com/dav/cal" {
		t.Fatalf("CalDAVURL = %q, want https://webmail.example.com/dav/cal", cfg.Server.CalDAVURL)
	}
	if cfg.Server.CardDAVURL != "https://webmail.example.com/dav/card" {
		t.Fatalf("CardDAVURL = %q, want https://webmail.example.com/dav/card", cfg.Server.CardDAVURL)
	}
}
