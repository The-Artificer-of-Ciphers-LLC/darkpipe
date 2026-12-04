// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 The Artificer of Ciphers, LLC

package profileserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/darkpipe/darkpipe/internal/privacy"
	"github.com/darkpipe/darkpipe/profiles/pkg/authpolicy"
	"github.com/darkpipe/darkpipe/profiles/pkg/autoconfig"
	"github.com/darkpipe/darkpipe/profiles/pkg/autodiscover"
	"github.com/darkpipe/darkpipe/profiles/pkg/onboarding"
)

// logEmail returns the email address redacted for logging, unless debug is enabled.
func logEmail(email string, debug bool) string {
	if debug {
		return email
	}
	return privacy.RedactEmail(email)
}

func verifyBasicAuth(w http.ResponseWriter, r *http.Request, auth authpolicy.Module, realm string, requireEmailUsername bool) (string, bool) {
	user, pass, ok := r.BasicAuth()
	if !ok {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Basic realm="%s"`, realm))
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return "", false
	}
	identity, err := auth.Verify(user, pass, requireEmailUsername)
	if err != nil {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Basic realm="%s"`, realm))
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return "", false
	}
	return identity, true
}

func basicAuthMiddleware(auth authpolicy.Module, realm string, requireEmailUsername bool, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := verifyBasicAuth(w, r, auth, realm, requireEmailUsername); !ok {
			return
		}
		next(w, r)
	}
}

// ProfileHandler handles profile, autoconfig, autodiscover, health, and QR HTTP requests.
type ProfileHandler struct {
	Onboarding onboarding.Module
	Auth       authpolicy.Module
	Config     Config
}

// HandleProfileDownload handles GET /profile/download?token=<token>.
func (h *ProfileHandler) HandleProfileDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	token := r.URL.Query().Get("token")
	if token == "" {
		http.Error(w, "Missing token parameter", http.StatusBadRequest)
		return
	}

	profileData, email, err := h.Onboarding.GenerateMobileConfigFromToken(token)
	if err != nil {
		switch err.(type) {
		case onboarding.ErrInvalidToken, onboarding.ErrExpiredToken, onboarding.ErrUsedToken:
			http.Error(w, "Invalid, expired, or already-used token", http.StatusUnauthorized)
		default:
			log.Printf("Profile onboarding error: %v", err)
			http.Error(w, "Internal server error", http.StatusInternalServerError)
		}
		return
	}

	w.Header().Set("Content-Type", "application/x-apple-aspen-config")
	w.Header().Set("Content-Disposition", `attachment; filename="darkpipe-mail.mobileconfig"`)
	w.WriteHeader(http.StatusOK)
	w.Write(profileData)

	log.Printf("Profile downloaded for %s (token: %s)", logEmail(email, h.Config.DebugLogging), token[:8])
}

// HandleAutoconfig handles GET /mail/config-v1.1.xml?emailaddress=<email>.
func (h *ProfileHandler) HandleAutoconfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	xml, err := autoconfig.GenerateAutoconfig(h.Config.Domain, h.Config.Hostname)
	if err != nil {
		log.Printf("Autoconfig generation error: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	w.Write(xml)
}

// HandleAutodiscover handles GET/POST /autodiscover/autodiscover.xml.
func (h *ProfileHandler) HandleAutodiscover(w http.ResponseWriter, r *http.Request) {
	var email string

	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		defer r.Body.Close()
		body, err := io.ReadAll(r.Body)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				http.Error(w, "Request body too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "Bad request", http.StatusBadRequest)
			return
		}

		parsedEmail, err := autodiscover.ExtractEmailFromRequest(body)
		if err != nil {
			http.Error(w, "Invalid autodiscover request", http.StatusBadRequest)
			return
		}
		email = parsedEmail
	}

	xml, err := autodiscover.GenerateAutodiscover(email, h.Config.Hostname)
	if err != nil {
		log.Printf("Autodiscover generation error: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	w.Write(xml)
}

// HandleHealth handles GET /health.
func (h *ProfileHandler) HandleHealth(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("OK"))
}

// HandleQRGenerate handles GET /qr/generate?email=<email>.
func (h *ProfileHandler) HandleQRGenerate(w http.ResponseWriter, r *http.Request) {
	if _, ok := verifyBasicAuth(w, r, h.Auth, "QR Generation", false); !ok {
		return
	}

	email := r.URL.Query().Get("email")
	if email == "" {
		http.Error(w, "Missing email parameter", http.StatusBadRequest)
		return
	}

	png, err := h.Onboarding.GenerateQRPNG(email, 256)
	if err != nil {
		log.Printf("QR code generation error: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="qr-%s.png"`, email))
	w.WriteHeader(http.StatusOK)
	w.Write(png)

	log.Printf("QR code generated for %s", logEmail(email, h.Config.DebugLogging))
}

// HandleQRImage handles GET /qr/image?email=<email>.
func (h *ProfileHandler) HandleQRImage(w http.ResponseWriter, r *http.Request) {
	if _, ok := verifyBasicAuth(w, r, h.Auth, "QR Generation", false); !ok {
		return
	}

	email := r.URL.Query().Get("email")
	if email == "" {
		http.Error(w, "Missing email parameter", http.StatusBadRequest)
		return
	}

	png, err := h.Onboarding.GenerateQRPNG(email, 256)
	if err != nil {
		log.Printf("QR code generation error: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "image/png")
	w.WriteHeader(http.StatusOK)
	w.Write(png)
}

// LogRequest is middleware for request logging in JSON format.
func LogRequest(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		lw := &loggingResponseWriter{ResponseWriter: w, statusCode: http.StatusOK}
		next.ServeHTTP(lw, r)

		logEntry := map[string]interface{}{
			"method":     r.Method,
			"path":       r.URL.Path,
			"query":      privacy.RedactQueryParams(r.URL.RawQuery),
			"status":     lw.statusCode,
			"duration":   time.Since(start).Milliseconds(),
			"remote":     r.RemoteAddr,
			"user_agent": r.UserAgent(),
		}

		logJSON, _ := json.Marshal(logEntry)
		log.Println(string(logJSON))
	})
}

type loggingResponseWriter struct {
	http.ResponseWriter
	statusCode int
}

func (lw *loggingResponseWriter) WriteHeader(code int) {
	lw.statusCode = code
	lw.ResponseWriter.WriteHeader(code)
}
