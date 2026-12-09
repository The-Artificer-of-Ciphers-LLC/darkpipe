// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 The Artificer of Ciphers, LLC

package profileserver

import (
	"crypto/subtle"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/darkpipe/darkpipe/profiles/pkg/apppassword"
	"github.com/darkpipe/darkpipe/profiles/pkg/authpolicy"
	"github.com/darkpipe/darkpipe/profiles/pkg/onboarding"
	"github.com/darkpipe/darkpipe/profiles/pkg/qrcode"
)

// WebUIHandler handles web UI requests for device management.
type WebUIHandler struct {
	AppPassStore apppassword.Store
	Onboarding   onboarding.Module
	Auth         authpolicy.Module
	Config       Config
	templates    *template.Template
}

func parseWebUITemplates() (*template.Template, error) {
	tmpl, err := template.ParseFS(
		embedFS,
		"templates/add_device.html",
		"templates/add_device_result.html",
		"templates/device_list.html",
	)
	if err != nil {
		return nil, fmt.Errorf("parse web UI templates: %w", err)
	}
	return tmpl, nil
}

// Device represents a device (app password) in the UI.
type Device struct {
	ID         string
	Email      string
	DeviceName string
	CreatedAt  time.Time
	LastUsedAt time.Time
}

// AddDeviceData holds data for the add device page.
type AddDeviceData struct {
	Email     string
	Error     string
	Success   bool
	CSRFToken string
}

// AddDeviceResultData holds data for the add device result page.
type AddDeviceResultData struct {
	Email         string
	DeviceName    string
	AppPassword   string
	Platform      string
	QRCodeData    string
	ProfileURL    string
	Title         string
	Summary       string
	Steps         []string
	Fields        []onboarding.InstructionField
	DownloadLabel string
	TokenExpiry   string
	TokenTTL      string
}

// DeviceListData holds data for the device list page.
type DeviceListData struct {
	Email     string
	Devices   []Device
	Error     string
	Success   string
	CSRFToken string
}

// HandleDeviceList displays all devices for the authenticated user.
func (h *WebUIHandler) HandleDeviceList(w http.ResponseWriter, r *http.Request) {
	email, ok := verifyBasicAuth(w, r, h.Auth, "Device Management", true)
	if !ok {
		return
	}

	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	csrfToken := h.ensureCSRFCookie(w, r)

	appPasswords, err := h.AppPassStore.List(email)
	if err != nil {
		log.Printf("Failed to list app passwords for %s: %v", logEmail(email, h.Config.DebugLogging), err)
		h.renderDeviceList(w, email, nil, "Failed to load devices", "", csrfToken)
		return
	}

	devices := make([]Device, len(appPasswords))
	for i, ap := range appPasswords {
		devices[i] = Device{
			ID:         ap.ID,
			Email:      ap.Email,
			DeviceName: ap.DeviceName,
			CreatedAt:  ap.CreatedAt,
			LastUsedAt: ap.LastUsedAt,
		}
	}

	success := r.URL.Query().Get("success")
	h.renderDeviceList(w, email, devices, "", success, csrfToken)
}

// HandleAddDevice displays the add device form and processes submissions.
func (h *WebUIHandler) HandleAddDevice(w http.ResponseWriter, r *http.Request) {
	email, ok := verifyBasicAuth(w, r, h.Auth, "Device Management", true)
	if !ok {
		return
	}

	if r.Method == http.MethodGet {
		csrfToken := h.ensureCSRFCookie(w, r)
		h.renderAddDevice(w, email, "", false, csrfToken)
		return
	}

	if r.Method == http.MethodPost {
		h.processAddDevice(w, r, email)
		return
	}

	http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
}

func (h *WebUIHandler) processAddDevice(w http.ResponseWriter, r *http.Request, email string) {
	csrfToken := h.ensureCSRFCookie(w, r)
	if err := r.ParseForm(); err != nil {
		h.renderAddDevice(w, email, "Invalid form data", false, csrfToken)
		return
	}
	if !h.verifyCSRF(r) {
		http.Error(w, "Invalid CSRF token", http.StatusForbidden)
		return
	}

	deviceName := r.FormValue("device_name")
	platform := r.FormValue("platform")
	suppliedPassword := r.FormValue("app_password")

	if deviceName == "" {
		h.renderAddDevice(w, email, "Device name is required", false, csrfToken)
		return
	}

	if platform == "" {
		h.renderAddDevice(w, email, "Platform is required", false, csrfToken)
		return
	}

	issued, err := h.Onboarding.IssueOnboarding(onboarding.OnboardingIssueInput{
		Email:               email,
		DeviceName:          deviceName,
		Platform:            onboarding.Platform(platform),
		SuppliedAppPassword: suppliedPassword,
	})
	if err != nil {
		if unsupported, ok := err.(onboarding.ErrSuppliedAppPasswordUnsupported); ok {
			msg := "Supplied app passwords are not supported for profile downloads"
			if unsupported.ServerIssued {
				msg = "This mail server creates app passwords itself. Leave the app password empty."
			}
			h.renderAddDevice(w, email, msg, false, csrfToken)
			return
		}
		log.Printf("Failed to issue setup intent: %v", err)
		h.renderAddDevice(w, email, "Failed to create setup token", false, csrfToken)
		return
	}

	setup := issued.Setup
	data := AddDeviceResultData{
		Email:         email,
		DeviceName:    deviceName,
		Platform:      string(setup.Platform),
		QRCodeData:    setup.QRCodeData,
		ProfileURL:    setup.ProfileURL,
		Title:         setup.Title,
		Steps:         setup.Steps,
		DownloadLabel: setup.DownloadLabel,
		TokenExpiry:   setup.TokenExpiry,
		TokenTTL:      setup.TokenTTL,
	}
	if !issued.Deferred {
		data.AppPassword = issued.AppPassword
		data.Summary = setup.Summary
		data.Fields = setup.Fields
	}

	h.renderAddDeviceResult(w, data)
}

func (h *WebUIHandler) renderAddDeviceResult(w http.ResponseWriter, data AddDeviceResultData) {
	if err := h.templates.ExecuteTemplate(w, "add_device_result.html", data); err != nil {
		log.Printf("Template execution error: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// HandleRevokeDevice revokes an app password owned by the authenticated user (or any device for admin).
func (h *WebUIHandler) HandleRevokeDevice(w http.ResponseWriter, r *http.Request) {
	email, ok := verifyBasicAuth(w, r, h.Auth, "Device Management", true)
	if !ok {
		return
	}

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Redirect(w, r, "/devices?error=Invalid+form+data", http.StatusSeeOther)
		return
	}
	if !h.verifyCSRF(r) {
		http.Error(w, "Invalid CSRF token", http.StatusForbidden)
		return
	}

	deviceID := r.FormValue("device_id")
	if deviceID == "" {
		http.Redirect(w, r, "/devices?error=Missing+device+ID", http.StatusSeeOther)
		return
	}

	if h.Config.AdminUser == "" || !strings.EqualFold(email, h.Config.AdminUser) {
		devices, err := h.AppPassStore.List(email)
		if err != nil {
			log.Printf("Failed to verify device ownership for %s: %v", logEmail(email, h.Config.DebugLogging), err)
			http.Redirect(w, r, "/devices?error=Failed+to+verify+device+ownership", http.StatusSeeOther)
			return
		}
		owned := false
		for _, d := range devices {
			if d.ID == deviceID {
				owned = true
				break
			}
		}
		if !owned {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
	}

	if err := h.AppPassStore.Revoke(deviceID); err != nil {
		log.Printf("Failed to revoke device %s: %v", deviceID, err)
		http.Redirect(w, r, "/devices?error=Failed+to+revoke+device", http.StatusSeeOther)
		return
	}

	http.Redirect(w, r, "/devices?success=Device+revoked+successfully", http.StatusSeeOther)
}

func (h *WebUIHandler) renderDeviceList(w http.ResponseWriter, email string, devices []Device, errorMsg, successMsg, csrfToken string) {
	data := DeviceListData{
		Email:     email,
		Devices:   devices,
		Error:     errorMsg,
		Success:   successMsg,
		CSRFToken: csrfToken,
	}

	if err := h.templates.ExecuteTemplate(w, "device_list.html", data); err != nil {
		log.Printf("Template execution error: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

func (h *WebUIHandler) renderAddDevice(w http.ResponseWriter, email string, errorMsg string, success bool, csrfToken string) {
	data := AddDeviceData{
		Email:     email,
		Error:     errorMsg,
		Success:   success,
		CSRFToken: csrfToken,
	}

	if err := h.templates.ExecuteTemplate(w, "add_device.html", data); err != nil {
		log.Printf("Template execution error: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

const csrfCookieName = "csrf_token"

func (h *WebUIHandler) ensureCSRFCookie(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie(csrfCookieName); err == nil && c.Value != "" {
		return c.Value
	}
	token, err := qrcode.GenerateSecureToken()
	if err != nil {
		log.Printf("Failed to generate CSRF token: %v", err)
		return ""
	}
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
	})
	return token
}

func (h *WebUIHandler) verifyCSRF(r *http.Request) bool {
	c, err := r.Cookie(csrfCookieName)
	if err != nil || c.Value == "" {
		return false
	}
	formToken := r.FormValue("csrf_token")
	if formToken == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(formToken)) == 1
}

// ServeStatic serves embedded static assets.
func (h *WebUIHandler) ServeStatic(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/static/")
	if path == "" || strings.Contains(path, "..") {
		http.NotFound(w, r)
		return
	}

	content, err := embedFS.ReadFile("static/" + path)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	if strings.HasSuffix(path, ".css") {
		w.Header().Set("Content-Type", "text/css")
	} else if strings.HasSuffix(path, ".js") {
		w.Header().Set("Content-Type", "application/javascript")
	}

	w.Write(content)
}
