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

	"github.com/darkpipe/darkpipe/monitoring/alert"
	"github.com/darkpipe/darkpipe/monitoring/cert"
	"github.com/darkpipe/darkpipe/monitoring/delivery"
	"github.com/darkpipe/darkpipe/monitoring/health"
	"github.com/darkpipe/darkpipe/monitoring/queue"
	"github.com/darkpipe/darkpipe/monitoring/status"
	"github.com/darkpipe/darkpipe/profiles/pkg/apppassword"
	"github.com/darkpipe/darkpipe/profiles/pkg/authpolicy"
	"github.com/darkpipe/darkpipe/profiles/pkg/mobileconfig"
	"github.com/darkpipe/darkpipe/profiles/pkg/onboarding"
	"github.com/darkpipe/darkpipe/profiles/pkg/qrcode"
)

//go:embed templates/*.html static/*.css
var embedFS embed.FS

// Server encapsulates the profile HTTP server, onboarding/auth modules, and monitoring loops.
type Server struct {
	config          Config
	handler         http.Handler
	tokenStore      *qrcode.MemoryTokenStore
	appPassStore    apppassword.Store
	auth            authpolicy.Module
	onboarding      onboarding.Module
	healthChecker   *health.Checker
	aggregator      *status.StatusAggregator
	deliveryTracker *delivery.DeliveryTracker
	notifier        *alert.AlertNotifier
	alertInterval   time.Duration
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
	auth := authpolicy.New(authpolicy.Config{
		AdminUser: cfg.AdminUser,
		AdminPass: cfg.AdminPass,
	})

	mailHost := resolveMailServerHost(cfg.MailServerHost, cfg.MailServerType)
	healthChecker := health.NewChecker()
	healthChecker.RegisterCheck("postfix", health.NewPostfixChecker(mailHost))
	healthChecker.RegisterCheck("imap", health.NewIMAPChecker(mailHost))
	if cfg.MonitorTunnel {
		healthChecker.RegisterCheck("tunnel", health.CheckTunnel)
	}

	deliveryTracker := delivery.NewDeliveryTracker(0)
	aggregator := status.NewStatusAggregator(
		healthChecker,
		queue.GetQueueStats,
		deliveryTracker,
		cert.NewCertWatcher(cfg.MonitorCertPaths),
	)
	notifier := newAlertNotifier(cfg)

	alertInterval := cfg.AlertInterval
	if alertInterval <= 0 {
		alertInterval = 5 * time.Minute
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
	registerProfileRoutes(mux, profileHandler, webUI, auth, healthChecker, aggregator, statusTmpl)

	return &Server{
		config:          cfg,
		handler:         LogRequest(mux),
		tokenStore:      tokenStore,
		appPassStore:    appPassStore,
		auth:            auth,
		onboarding:      onboard,
		healthChecker:   healthChecker,
		aggregator:      aggregator,
		deliveryTracker: deliveryTracker,
		notifier:        notifier,
		alertInterval:   alertInterval,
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

	if s.config.MonitorHealthcheckURL != "" {
		pinger := status.NewHealthchecksPinger(s.config.MonitorHealthcheckURL, 0)
		go pinger.Run(runCtx, func() (*status.SystemStatus, error) {
			return s.aggregator.GetStatus(runCtx)
		})
		log.Printf("Push monitoring enabled (URL: %s)", s.config.MonitorHealthcheckURL)
	}

	if s.notifier != nil {
		go s.runAlertLoop(runCtx, s.alertInterval)
	}

	go delivery.StartLogIngestion(runCtx, s.config.MonitorLogPath, s.deliveryTracker)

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
		return store, fmt.Sprintf("Using Dovecot app password store (path: %s)", cfg.AppPasswordStorePath), nil
	case "maddy":
		return store, fmt.Sprintf("Using Maddy app password store (path: %s)", cfg.AppPasswordStorePath), nil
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
	auth authpolicy.Module,
	healthChecker *health.Checker,
	aggregator *status.StatusAggregator,
	statusTmpl *template.Template,
) {
	mux.HandleFunc("/profile/download", handler.HandleProfileDownload)
	mux.HandleFunc("/mail/config-v1.1.xml", handler.HandleAutoconfig)
	mux.HandleFunc("/.well-known/autoconfig/mail/config-v1.1.xml", handler.HandleAutoconfig)
	mux.HandleFunc("/autodiscover/autodiscover.xml", handler.HandleAutodiscover)
	mux.HandleFunc("/health", handler.HandleHealth)
	mux.HandleFunc("/health/live", health.LivenessHandler(healthChecker))
	mux.HandleFunc("/health/ready", health.ReadinessHandler(healthChecker))
	mux.HandleFunc("/qr/generate", basicAuthMiddleware(auth, "QR Generation", false, handler.HandleQRGenerate))
	mux.HandleFunc("/qr/image", basicAuthMiddleware(auth, "QR Generation", false, handler.HandleQRImage))

	mux.HandleFunc("/status", basicAuthMiddleware(auth, "QR Generation", false, status.HandleDashboard(aggregator, statusTmpl)))
	mux.HandleFunc("/status/api", basicAuthMiddleware(auth, "QR Generation", false, status.HandleStatusAPI(aggregator)))

	mux.HandleFunc("/devices", webUI.HandleDeviceList)
	mux.HandleFunc("/devices/add", webUI.HandleAddDevice)
	mux.HandleFunc("/devices/revoke", webUI.HandleRevokeDevice)
	mux.HandleFunc("/static/", webUI.ServeStatic)
}

func newAlertNotifier(cfg Config) *alert.AlertNotifier {
	var channels []alert.AlertChannel
	if cfg.MonitorAlertEmail != "" {
		smtpAddr := cfg.MonitorSMTPAddr
		if smtpAddr == "" {
			smtpAddr = "localhost:25"
		}
		from := cfg.MonitorAlertFrom
		if from == "" {
			from = "darkpipe@localhost"
		}
		channels = append(channels, alert.NewEmailChannel(alert.EmailConfig{
			SMTPAddr: smtpAddr,
			From:     from,
			To:       cfg.MonitorAlertEmail,
		}))
	}
	if cfg.MonitorWebhookURL != "" {
		channels = append(channels, alert.NewWebhookChannel(cfg.MonitorWebhookURL))
	}
	if cfg.MonitorCLIAlertPath != "" {
		channels = append(channels, alert.NewCLIFileChannel(cfg.MonitorCLIAlertPath))
	}
	if len(channels) == 0 {
		return nil
	}
	return alert.NewAlertNotifier(channels, alert.NewRateLimiter(0))
}

func (s *Server) runAlertLoop(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.evaluateAndSendAlerts(ctx)
		}
	}
}

func (s *Server) evaluateAndSendAlerts(ctx context.Context) {
	if s.notifier == nil || s.aggregator == nil {
		return
	}
	sysStatus, err := s.aggregator.GetStatus(ctx)
	if err != nil || sysStatus == nil {
		return
	}

	if err := s.notifier.DispatchEvaluation(ctx, sysStatus.Evaluation()); err != nil {
		log.Printf("WARNING: Failed to dispatch alerts: %v", err)
	}
}
