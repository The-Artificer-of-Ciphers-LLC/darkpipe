// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 The Artificer of Ciphers, LLC

package profileserver

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"time"

	"github.com/darkpipe/darkpipe/monitoring/runtime"
	"github.com/darkpipe/darkpipe/profiles/pkg/apppassword"
	"github.com/darkpipe/darkpipe/profiles/pkg/mobileconfig"
	"github.com/darkpipe/darkpipe/profiles/pkg/onboarding"
	"github.com/darkpipe/darkpipe/profiles/pkg/qrcode"
)

//go:embed templates/*.html static/*.css
var embedFS embed.FS

// Server encapsulates the profile HTTP server, onboarding/auth modules, and monitoring runtime.
type Server struct {
	config       Config
	handler      http.Handler
	tokenStore   *qrcode.MemoryTokenStore
	appPassStore apppassword.Store
	auth         authVerifier
	onboarding   onboarding.Module
	monitor      *runtime.Runtime
}

// New constructs a Server with all dependencies wired and templates parsed.
func New(cfg Config) (*Server, error) {
	if cfg.AdminPass == "" {
		log.Println("WARNING: ADMIN_PASSWORD not set, QR generation endpoints will be insecure")
	}

	appPassStore, storeLabel, err := openAppPasswordStore(cfg)
	if err != nil {
		return nil, err
	}
	log.Print(storeLabel)

	tokenStore := qrcode.NewMemoryTokenStore()

	statusTmpl, err := parseStatusTemplate()
	if err != nil {
		_ = tokenStore.Close()
		return nil, err
	}

	webUITmpl, err := parseWebUITemplates()
	if err != nil {
		_ = tokenStore.Close()
		return nil, err
	}

	profileGen := &mobileconfig.ProfileGenerator{}
	onboard := onboarding.New(profileGen, tokenStore, appPassStore, onboarding.Config{
		Domain:        cfg.Domain,
		Hostname:      cfg.Hostname,
		PublicBaseURL: cfg.PublicBaseURL,
		CalDAVURL:     cfg.CalDAVURL,
		CardDAVURL:    cfg.CardDAVURL,
		CalDAVPort:    cfg.CalDAVPort,
		CardDAVPort:   cfg.CardDAVPort,
	})
	auth := newAuthPolicy(authConfig{
		AdminUser: cfg.AdminUser,
		AdminPass: cfg.AdminPass,
	})

	monCfg := cfg.Monitor
	if monCfg.MailServerType == "" {
		monCfg.MailServerType = cfg.MailServerType
	}
	if monCfg.MailServerHost == "" {
		monCfg.MailServerHost = resolveMailServerHost(cfg.MailServerHost, cfg.MailServerType)
	}
	if monCfg.Hostname == "" {
		monCfg.Hostname = cfg.Hostname
	}
	if cfg.AlertInterval > 0 {
		monCfg.AlertInterval = cfg.AlertInterval
	}
	monCfg.StatusTemplate = statusTmpl

	monitor, err := runtime.New(monCfg)
	if err != nil {
		_ = tokenStore.Close()
		return nil, fmt.Errorf("init monitoring runtime: %w", err)
	}

	profileHandler := &ProfileHandler{
		Onboarding: onboard,
		Auth:       auth,
		Config:     cfg,
	}
	webUI := &WebUIHandler{
		AppPassStore: appPassStore,
		Onboarding:   onboard,
		Auth:         auth,
		Config:       cfg,
		templates:    webUITmpl,
	}

	mux := http.NewServeMux()
	registerProfileRoutes(mux, profileHandler, webUI, auth, monitor, statusTmpl)

	return &Server{
		config:       cfg,
		handler:      LogRequest(mux),
		tokenStore:   tokenStore,
		appPassStore: appPassStore,
		auth:         auth,
		onboarding:   onboard,
		monitor:      monitor,
	}, nil
}

// Handler returns the root HTTP handler (including request logging middleware).
func (s *Server) Handler() http.Handler {
	return s.handler
}

// Run starts background monitoring loops and the HTTP server, stopping gracefully when ctx is cancelled.
func (s *Server) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer func() {
		if s.tokenStore != nil {
			_ = s.tokenStore.Close()
		}
	}()

	s.monitor.Run(runCtx)

	port := s.config.Port
	if port == "" {
		port = "8090"
	}
	httpServer := &http.Server{
		Addr:         ":" + port,
		Handler:      s.handler,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	serverErr := make(chan error, 1)
	go func() {
		log.Printf("Profile server listening on port %s", port)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
			return
		}
		serverErr <- nil
	}()

	select {
	case <-runCtx.Done():
		log.Println("Context cancelled, shutting down server...")
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutdownCancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("server forced to shutdown: %w", err)
		}
		return <-serverErr
	case err := <-serverErr:
		if err != nil {
			return fmt.Errorf("server error: %w", err)
		}
		return nil
	}
}

func openAppPasswordStore(cfg Config) (apppassword.Store, string, error) {
	store, err := apppassword.Open(apppassword.Config{
		Backend:   cfg.MailServerType,
		StorePath: cfg.AppPasswordStorePath,
		Stalwart:  cfg.Stalwart,
	})
	if err != nil {
		return nil, "", err
	}

	switch cfg.MailServerType {
	case "stalwart":
		return store, "Using Stalwart app password store", nil
	case "dovecot", "postfix-dovecot":
		return store, "Using Dovecot app password store", nil
	case "maddy":
		return store, "Using Maddy app password store", nil
	default:
		return store, fmt.Sprintf("Using %s app password store", cfg.MailServerType), nil
	}
}

func parseStatusTemplate() (*template.Template, error) {
	tmpl, err := template.New("status.html").Funcs(template.FuncMap{
		"mul": func(value int, multiplier float64) float64 {
			return float64(value) * multiplier
		},
	}).ParseFS(embedFS, "templates/status.html")
	if err != nil {
		return nil, fmt.Errorf("parse status template: %w", err)
	}
	return tmpl, nil
}

func registerProfileRoutes(
	mux *http.ServeMux,
	handler *ProfileHandler,
	webUI *WebUIHandler,
	auth authVerifier,
	monitor *runtime.Runtime,
	statusTmpl *template.Template,
) {
	mux.HandleFunc("/profile/download", handler.HandleProfileDownload)
	mux.HandleFunc("/mail/config-v1.1.xml", handler.HandleAutoconfig)
	mux.HandleFunc("/.well-known/autoconfig/mail/config-v1.1.xml", handler.HandleAutoconfig)
	mux.HandleFunc("/autodiscover/autodiscover.xml", handler.HandleAutodiscover)
	mux.HandleFunc("/health", handler.HandleHealth)
	mux.HandleFunc("/qr/generate", basicAuthMiddleware(auth, "QR Generation", false, handler.HandleQRGenerate))
	mux.HandleFunc("/qr/image", basicAuthMiddleware(auth, "QR Generation", false, handler.HandleQRImage))

	monitor.RegisterHandlers(mux, func(next http.HandlerFunc) http.HandlerFunc {
		return basicAuthMiddleware(auth, "QR Generation", false, next)
	}, statusTmpl)

	mux.HandleFunc("/devices", webUI.HandleDeviceList)
	mux.HandleFunc("/devices/add", webUI.HandleAddDevice)
	mux.HandleFunc("/devices/revoke", webUI.HandleRevokeDevice)
	mux.HandleFunc("/static/", webUI.ServeStatic)
}
