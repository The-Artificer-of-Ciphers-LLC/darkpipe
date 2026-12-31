// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 The Artificer of Ciphers, LLC

package profileserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/darkpipe/darkpipe/profiles/pkg/apppassword"
	"github.com/darkpipe/darkpipe/profiles/pkg/onboarding"
	"github.com/darkpipe/darkpipe/profiles/pkg/qrcode"
)

func newTestServer(t *testing.T, adminUser, adminPass string) *Server {
	t.Helper()
	storePath := filepath.Join(t.TempDir(), "app-passwords.json")
	srv, err := New(Config{
		Domain:               "example.com",
		Hostname:             "mail.example.com",
		PublicBaseURL:        "https://webmail.example.com",
		CalDAVURL:            "https://webmail.example.com/dav/cal",
		CardDAVURL:           "https://webmail.example.com/dav/card",
		CalDAVPort:           443,
		CardDAVPort:          443,
		AdminUser:            adminUser,
		AdminPass:            adminPass,
		Port:                 "0",
		MailServerType:       "maddy",
		MailServerHost:       "127.0.0.1",
		AppPasswordStorePath: storePath,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	t.Cleanup(func() {
		_ = srv.tokenStore.Close()
	})
	return srv
}

func TestLoadConfigFromEnv(t *testing.T) {
	t.Setenv("MAIL_DOMAIN", "custom.org")
	t.Setenv("MAIL_HOSTNAME", "mx.custom.org")
	t.Setenv("PUBLIC_BASE_URL", "portal.custom.org/")
	t.Setenv("MAIL_SERVER_TYPE", "stalwart")
	t.Setenv("PROFILE_DEBUG", "true")
	t.Setenv("PROFILE_SERVER_PORT", "9090")

	cfg := LoadConfigFromEnv()
	if cfg.Domain != "custom.org" {
		t.Fatalf("Domain = %q, want custom.org", cfg.Domain)
	}
	if cfg.PublicBaseURL != "https://portal.custom.org" {
		t.Fatalf("PublicBaseURL = %q, want https://portal.custom.org", cfg.PublicBaseURL)
	}
	if cfg.CalDAVURL != "https://portal.custom.org/dav/cal" {
		t.Fatalf("CalDAVURL = %q, want https://portal.custom.org/dav/cal", cfg.CalDAVURL)
	}
	if cfg.CardDAVURL != "https://portal.custom.org/dav/card" {
		t.Fatalf("CardDAVURL = %q, want https://portal.custom.org/dav/card", cfg.CardDAVURL)
	}
	if !cfg.DebugLogging {
		t.Fatal("DebugLogging = false, want true")
	}
	if cfg.Port != "9090" {
		t.Fatalf("Port = %q, want 9090", cfg.Port)
	}
}

func TestNewRejectsUnknownBackend(t *testing.T) {
	_, err := New(Config{MailServerType: "unknown-backend"})
	if err == nil {
		t.Fatal("New() error = nil, want error for unknown backend")
	}
}

func TestServerRoutesHealthAutoconfigAutodiscoverStatic(t *testing.T) {
	srv := newTestServer(t, "admin", "secret")
	h := srv.Handler()

	// /health and /health/live
	for _, path := range []string{"/health", "/health/live"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
		}
	}

	// /health/ready (responds with JSON or 200/503 depending on local ports)
	recReady := httptest.NewRecorder()
	h.ServeHTTP(recReady, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
	if recReady.Code != http.StatusOK && recReady.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /health/ready status = %d, want 200 or 503", recReady.Code)
	}

	// /mail/config-v1.1.xml and /.well-known/autoconfig/mail/config-v1.1.xml
	for _, path := range []string{"/mail/config-v1.1.xml?emailaddress=user@example.com", "/.well-known/autoconfig/mail/config-v1.1.xml"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "mail.example.com") {
			t.Fatalf("GET %s body missing hostname", path)
		}
	}

	// /autodiscover/autodiscover.xml POST
	adBody := `<Autodiscover xmlns="http://schemas.microsoft.com/exchange/autodiscover/outlook/requestschema/2006"><Request><EMailAddress>user@example.com</EMailAddress></Request></Autodiscover>`
	recAD := httptest.NewRecorder()
	h.ServeHTTP(recAD, httptest.NewRequest(http.MethodPost, "/autodiscover/autodiscover.xml", strings.NewReader(adBody)))
	if recAD.Code != http.StatusOK {
		t.Fatalf("POST /autodiscover/autodiscover.xml status = %d, want 200", recAD.Code)
	}
	if !strings.Contains(recAD.Body.String(), "mail.example.com") {
		t.Fatalf("autodiscover response missing hostname")
	}

	// /static/style.css and traversal guard
	recCSS := httptest.NewRecorder()
	h.ServeHTTP(recCSS, httptest.NewRequest(http.MethodGet, "/static/style.css", nil))
	if recCSS.Code != http.StatusOK {
		t.Fatalf("GET /static/style.css status = %d, want 200", recCSS.Code)
	}
	if !strings.Contains(recCSS.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("Content-Type = %q, want text/css", recCSS.Header().Get("Content-Type"))
	}

	recMissingStatic := httptest.NewRecorder()
	h.ServeHTTP(recMissingStatic, httptest.NewRequest(http.MethodGet, "/static/nonexistent.css", nil))
	if recMissingStatic.Code != http.StatusNotFound {
		t.Fatalf("GET /static/nonexistent.css status = %d, want 404", recMissingStatic.Code)
	}

	recTraversal := httptest.NewRecorder()
	h.ServeHTTP(recTraversal, httptest.NewRequest(http.MethodGet, "/static/../templates/status.html", nil))
	if recTraversal.Code == http.StatusOK {
		t.Fatalf("GET traversal status = %d, want non-200", recTraversal.Code)
	}
}

func TestServerQRStatusAndProfileDownloadRoutes(t *testing.T) {
	srv := newTestServer(t, "admin", "secret")
	h := srv.Handler()

	// Unauthenticated /qr/generate -> 401 with QR Generation realm
	recUnauth := httptest.NewRecorder()
	h.ServeHTTP(recUnauth, httptest.NewRequest(http.MethodGet, "/qr/generate?email=user@example.com", nil))
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth /qr/generate status = %d, want 401", recUnauth.Code)
	}
	if got := recUnauth.Header().Get("WWW-Authenticate"); !strings.Contains(got, `realm="QR Generation"`) {
		t.Fatalf("WWW-Authenticate = %q, want QR Generation realm", got)
	}

	// Authenticated /qr/generate and /qr/image with non-email admin user (requireEmailUsername=false)
	for _, path := range []string{"/qr/generate?email=user@example.com", "/qr/image?email=user@example.com"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.SetBasicAuth("admin", "secret")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != "image/png" {
			t.Fatalf("GET %s Content-Type = %q, want image/png", path, got)
		}
	}

	// /status and /status/api require auth and succeed with non-email admin user
	reqStatus := httptest.NewRequest(http.MethodGet, "/status", nil)
	reqStatus.SetBasicAuth("admin", "secret")
	recStatus := httptest.NewRecorder()
	h.ServeHTTP(recStatus, reqStatus)
	if recStatus.Code != http.StatusOK {
		t.Fatalf("GET /status status = %d, want 200", recStatus.Code)
	}

	reqStatusAPI := httptest.NewRequest(http.MethodGet, "/status/api", nil)
	reqStatusAPI.SetBasicAuth("admin", "secret")
	recStatusAPI := httptest.NewRecorder()
	h.ServeHTTP(recStatusAPI, reqStatusAPI)
	if recStatusAPI.Code != http.StatusOK {
		t.Fatalf("GET /status/api status = %d, want 200", recStatusAPI.Code)
	}
	var statusPayload map[string]any
	if err := json.Unmarshal(recStatusAPI.Body.Bytes(), &statusPayload); err != nil {
		t.Fatalf("unmarshal /status/api: %v", err)
	}

	// /profile/download with real token + single-use enforcement
	token, err := srv.tokenStore.CreateIntent("user@example.com", "iPhone", "ios", time.Now().Add(15*time.Minute))
	if err != nil {
		t.Fatalf("CreateIntent error = %v", err)
	}

	recDL := httptest.NewRecorder()
	h.ServeHTTP(recDL, httptest.NewRequest(http.MethodGet, "/profile/download?token="+token, nil))
	if recDL.Code != http.StatusOK {
		t.Fatalf("GET /profile/download status = %d, want 200", recDL.Code)
	}
	if !bytes.Contains(recDL.Body.Bytes(), []byte("<?xml")) {
		t.Fatalf("expected mobileconfig plist XML")
	}

	recReuse := httptest.NewRecorder()
	h.ServeHTTP(recReuse, httptest.NewRequest(http.MethodGet, "/profile/download?token="+token, nil))
	if recReuse.Code != http.StatusUnauthorized {
		t.Fatalf("reused token status = %d, want 401", recReuse.Code)
	}

	recMissing := httptest.NewRecorder()
	h.ServeHTTP(recMissing, httptest.NewRequest(http.MethodGet, "/profile/download", nil))
	if recMissing.Code != http.StatusBadRequest {
		t.Fatalf("missing token status = %d, want 400", recMissing.Code)
	}
}

func TestServerDevicesRoutesAndCSRF(t *testing.T) {
	srv := newTestServer(t, "admin@example.com", "secret")
	h := srv.Handler()

	// Non-email username rejected on /devices (requireEmailUsername=true)
	reqNonEmail := httptest.NewRequest(http.MethodGet, "/devices", nil)
	reqNonEmail.SetBasicAuth("admin", "secret")
	recNonEmail := httptest.NewRecorder()
	h.ServeHTTP(recNonEmail, reqNonEmail)
	if recNonEmail.Code != http.StatusUnauthorized {
		t.Fatalf("non-email /devices status = %d, want 401", recNonEmail.Code)
	}
	if got := recNonEmail.Header().Get("WWW-Authenticate"); !strings.Contains(got, `realm="Device Management"`) {
		t.Fatalf("WWW-Authenticate = %q, want Device Management realm", got)
	}

	// GET /devices/add sets CSRF cookie
	reqGetAdd := httptest.NewRequest(http.MethodGet, "/devices/add", nil)
	reqGetAdd.SetBasicAuth("admin@example.com", "secret")
	recGetAdd := httptest.NewRecorder()
	h.ServeHTTP(recGetAdd, reqGetAdd)
	if recGetAdd.Code != http.StatusOK {
		t.Fatalf("GET /devices/add status = %d, want 200", recGetAdd.Code)
	}
	var csrfCookie *http.Cookie
	for _, c := range recGetAdd.Result().Cookies() {
		if c.Name == csrfCookieName {
			csrfCookie = c
			break
		}
	}
	if csrfCookie == nil || csrfCookie.Value == "" {
		t.Fatal("missing CSRF cookie on GET /devices/add")
	}

	// POST /devices/add without CSRF -> 403
	formNoCSRF := url.Values{"device_name": {"Pixel"}, "platform": {"android"}}
	reqNoCSRF := httptest.NewRequest(http.MethodPost, "/devices/add", strings.NewReader(formNoCSRF.Encode()))
	reqNoCSRF.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqNoCSRF.SetBasicAuth("admin@example.com", "secret")
	recNoCSRF := httptest.NewRecorder()
	h.ServeHTTP(recNoCSRF, reqNoCSRF)
	if recNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("POST /devices/add without CSRF status = %d, want 403", recNoCSRF.Code)
	}

	// POST /devices/add with valid CSRF creates device
	formAdd := url.Values{
		"csrf_token":  {csrfCookie.Value},
		"device_name": {"Pixel 9"},
		"platform":    {"android"},
	}
	reqPostAdd := httptest.NewRequest(http.MethodPost, "/devices/add", strings.NewReader(formAdd.Encode()))
	reqPostAdd.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqPostAdd.AddCookie(csrfCookie)
	reqPostAdd.SetBasicAuth("admin@example.com", "secret")
	recPostAdd := httptest.NewRecorder()
	h.ServeHTTP(recPostAdd, reqPostAdd)
	if recPostAdd.Code != http.StatusOK {
		t.Fatalf("POST /devices/add status = %d, want 200", recPostAdd.Code)
	}

	// Verify device appears on GET /devices and can be revoked via POST /devices/revoke
	devices, err := srv.appPassStore.List("admin@example.com")
	if err != nil || len(devices) != 1 {
		t.Fatalf("List() = %d devices, err=%v; want 1", len(devices), err)
	}

	reqList := httptest.NewRequest(http.MethodGet, "/devices", nil)
	reqList.SetBasicAuth("admin@example.com", "secret")
	recList := httptest.NewRecorder()
	h.ServeHTTP(recList, reqList)
	if recList.Code != http.StatusOK || !strings.Contains(recList.Body.String(), "Pixel 9") {
		t.Fatalf("GET /devices status = %d, missing Pixel 9", recList.Code)
	}

	formRevoke := url.Values{
		"csrf_token": {csrfCookie.Value},
		"device_id":  {devices[0].ID},
	}
	reqRevoke := httptest.NewRequest(http.MethodPost, "/devices/revoke", strings.NewReader(formRevoke.Encode()))
	reqRevoke.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqRevoke.AddCookie(csrfCookie)
	reqRevoke.SetBasicAuth("admin@example.com", "secret")
	recRevoke := httptest.NewRecorder()
	h.ServeHTTP(recRevoke, reqRevoke)
	if recRevoke.Code != http.StatusSeeOther {
		t.Fatalf("POST /devices/revoke status = %d, want 303", recRevoke.Code)
	}

	remaining, err := srv.appPassStore.List("admin@example.com")
	if err != nil || len(remaining) != 0 {
		t.Fatalf("remaining devices = %d, err=%v; want 0", len(remaining), err)
	}
}

type stubAuthPolicy struct{}

func (stubAuthPolicy) Verify(username, password string, requireEmailUsername bool) (string, error) {
	if password != "secret" {
		return "", errAuthUnauthorized{}
	}
	if requireEmailUsername && !strings.Contains(username, "@") {
		return "", errAuthPolicyViolation{Reason: "email required"}
	}
	return username, nil
}

func TestHandleRevokeDeviceOwnershipScoped(t *testing.T) {
	store, err := apppassword.Open(apppassword.Config{
		Backend:   "maddy",
		StorePath: filepath.Join(t.TempDir(), "app-passwords.json"),
	})
	if err != nil {
		t.Fatalf("apppassword.Open error = %v", err)
	}
	aliceDev, err := store.Create("alice@example.com", "Alice Phone", "pw-alice-123456")
	if err != nil {
		t.Fatalf("Create alice device: %v", err)
	}
	bobDev, err := store.Create("bob@example.com", "Bob Phone", "pw-bob-123456")
	if err != nil {
		t.Fatalf("Create bob device: %v", err)
	}

	tokenStore := qrcode.NewMemoryTokenStore()
	t.Cleanup(func() { _ = tokenStore.Close() })
	tmpl, err := parseWebUITemplates()
	if err != nil {
		t.Fatalf("parseWebUITemplates: %v", err)
	}

	webUI := &WebUIHandler{
		AppPassStore: store,
		Onboarding:   onboarding.New(nil, tokenStore, store, onboarding.Config{Hostname: "mail.example.com"}),
		Auth:         stubAuthPolicy{},
		Config:       Config{AdminUser: "admin@example.com"},
		templates:    tmpl,
	}

	csrf := "test-csrf-token"
	makeReq := func(user, deviceID string) *httptest.ResponseRecorder {
		form := url.Values{"csrf_token": {csrf}, "device_id": {deviceID}}
		req := httptest.NewRequest(http.MethodPost, "/devices/revoke", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrf})
		req.SetBasicAuth(user, "secret")
		rec := httptest.NewRecorder()
		webUI.HandleRevokeDevice(rec, req)
		return rec
	}

	// Alice cannot revoke Bob's device -> 403 Forbidden
	if rec := makeReq("alice@example.com", bobDev.ID); rec.Code != http.StatusForbidden {
		t.Fatalf("alice revoking bob device status = %d, want 403", rec.Code)
	}

	// Alice can revoke her own device -> 303 SeeOther
	if rec := makeReq("alice@example.com", aliceDev.ID); rec.Code != http.StatusSeeOther {
		t.Fatalf("alice revoking own device status = %d, want 303", rec.Code)
	}

	// Admin can revoke Bob's device -> 303 SeeOther
	if rec := makeReq("admin@example.com", bobDev.ID); rec.Code != http.StatusSeeOther {
		t.Fatalf("admin revoking bob device status = %d, want 303", rec.Code)
	}
}

func TestServerRunGracefulShutdown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	srv, err := New(Config{
		Domain:               "example.com",
		Hostname:             "mail.example.com",
		AdminUser:            "admin",
		AdminPass:            "secret",
		Port:                 strconv.Itoa(port),
		MailServerType:       "maddy",
		MailServerHost:       "127.0.0.1",
		AppPasswordStorePath: filepath.Join(t.TempDir(), "app-passwords.json"),
		AlertInterval:        10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Run(ctx)
	}()

	// Wait briefly for server to start listening, then cancel context.
	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case runErr := <-errCh:
		if runErr != nil {
			t.Fatalf("Run() error = %v, want nil", runErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run() did not shut down within 3s")
	}

	// Subsequent Close() is safe and idempotent.
	if err := srv.tokenStore.Close(); err != nil {
		t.Fatalf("tokenStore.Close() error = %v", err)
	}
}

func TestDefaultAuthPolicyVerify(t *testing.T) {
	t.Parallel()

	mod := newAuthPolicy(authConfig{AdminUser: "admin@example.com", AdminPass: "s3cr3t"})

	if user, err := mod.Verify("admin@example.com", "s3cr3t", true); err != nil || user != "admin@example.com" {
		t.Fatalf("Verify valid = (%q, %v), want (admin@example.com, nil)", user, err)
	}
	if _, err := mod.Verify("admin@example.com", "wrong", false); err != (errAuthUnauthorized{}) {
		t.Fatalf("Verify wrong pass = %v, want errAuthUnauthorized", err)
	}
	if _, err := mod.Verify("other@example.com", "s3cr3t", false); err != (errAuthUnauthorized{}) {
		t.Fatalf("Verify wrong user = %v, want errAuthUnauthorized", err)
	}
	if _, err := mod.Verify("admin", "s3cr3t", true); err == nil {
		t.Fatal("Verify non-email with requireEmailUsername=true succeeded, want errAuthPolicyViolation")
	}

	unconfigured := newAuthPolicy(authConfig{})
	if _, err := unconfigured.Verify("admin", "s3cr3t", false); err == nil {
		t.Fatal("Verify unconfigured succeeded, want errAuthMisconfigured")
	}
}
