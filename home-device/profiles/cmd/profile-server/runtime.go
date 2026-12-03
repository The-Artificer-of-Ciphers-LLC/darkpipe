// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/darkpipe/darkpipe/monitoring/alert"
	"github.com/darkpipe/darkpipe/monitoring/cert"
	"github.com/darkpipe/darkpipe/monitoring/delivery"
	"github.com/darkpipe/darkpipe/monitoring/health"
	"github.com/darkpipe/darkpipe/monitoring/queue"
	"github.com/darkpipe/darkpipe/monitoring/status"
	"github.com/darkpipe/darkpipe/profiles/pkg/apppassword"
	"github.com/darkpipe/darkpipe/profiles/pkg/mobileconfig"
	"github.com/darkpipe/darkpipe/profiles/pkg/qrcode"
)

type profileRuntimeConfig struct {
	Server                ServerConfig
	Port                  string
	MailServerType        string
	MailServerHost        string
	AppPasswordStorePath  string
	MonitorCertPaths      []string
	MonitorHealthcheckURL string
	MonitorLogPath        string
	MonitorAlertEmail     string
	MonitorWebhookURL     string
	MonitorCLIAlertPath   string
	MonitorTunnel         bool
}

type profileRuntime struct {
	config          profileRuntimeConfig
	server          *http.Server
	aggregator      *status.StatusAggregator
	deliveryTracker *delivery.DeliveryTracker
	notifier        *alert.AlertNotifier
	triggerConfig   alert.TriggerConfig
	alertInterval   time.Duration

	mu     sync.Mutex
	cancel context.CancelFunc
}

func runProfileRuntime() error {
	runtime, err := newProfileRuntime(loadProfileRuntimeConfig())
	if err != nil {
		return err
	}
	return runtime.Run()
}

func loadProfileRuntimeConfig() profileRuntimeConfig {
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

	return profileRuntimeConfig{
		Server: ServerConfig{
			Domain:        getEnv("MAIL_DOMAIN", "example.com"),
			Hostname:      hostname,
			PublicBaseURL: publicBaseURL,
			CalDAVURL:     calDAVURL,
			CardDAVURL:    cardDAVURL,
			CalDAVPort:    getEnvInt("CALDAV_PORT", 443),
			CardDAVPort:   getEnvInt("CARDDAV_PORT", 443),
			AdminUser:     getEnv("ADMIN_USER", "admin"),
			AdminPass:     getEnv("ADMIN_PASSWORD", ""),
		},
		Port:                  getEnv("PROFILE_SERVER_PORT", "8090"),
		MailServerType:        mailServerType,
		MailServerHost:        resolveMailServerHost(os.Getenv("MAIL_SERVER_HOST"), mailServerType),
		AppPasswordStorePath:  getEnv("APP_PASSWORD_STORE_PATH", "/data/app-passwords.json"),
		MonitorCertPaths:      splitEnvList(os.Getenv("MONITOR_CERT_PATHS")),
		MonitorHealthcheckURL: os.Getenv("MONITOR_HEALTHCHECK_URL"),
		MonitorLogPath:        getEnv("MONITOR_LOG_PATH", "/var/log/mail.log"),
		MonitorAlertEmail:     os.Getenv("MONITOR_ALERT_EMAIL"),
		MonitorWebhookURL:     os.Getenv("MONITOR_WEBHOOK_URL"),
		MonitorCLIAlertPath:   getEnv("MONITOR_CLI_ALERT_PATH", "/data/monitoring/cli-alerts.json"),
		MonitorTunnel:         isTunnelConfigured(),
	}
}

func newProfileRuntime(cfg profileRuntimeConfig) (*profileRuntime, error) {
	if cfg.Server.AdminPass == "" {
		log.Println("WARNING: ADMIN_PASSWORD not set, QR generation endpoints will be insecure")
	}

	appPassStore, storeLabel, err := newAppPasswordStore(cfg.MailServerType, cfg.AppPasswordStorePath)
	if err != nil {
		return nil, err
	}
	log.Print(storeLabel)

	tokenStore := qrcode.NewMemoryTokenStore()
	handler := &ProfileHandler{
		ProfileGen:   &mobileconfig.ProfileGenerator{},
		TokenStore:   tokenStore,
		AppPassStore: appPassStore,
		Config:       cfg.Server,
	}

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

	webUI := NewWebUIHandler(appPassStore, tokenStore, cfg.Server)
	mux := http.NewServeMux()
	registerProfileRoutes(mux, handler, webUI, healthChecker, aggregator, loadStatusTemplate())

	server := &http.Server{
		Addr:         ":" + cfg.Port,
		Handler:      LogRequest(mux),
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	return &profileRuntime{
		config:          cfg,
		server:          server,
		aggregator:      aggregator,
		deliveryTracker: deliveryTracker,
		notifier:        notifier,
		triggerConfig:   alert.DefaultTriggerConfig(),
		alertInterval:   5 * time.Minute,
	}, nil
}

func newAppPasswordStore(mailServerType, storePath string) (apppassword.Store, string, error) {
	switch mailServerType {
	case "stalwart":
		return apppassword.NewStalwartStore(), "Using Stalwart app password store", nil
	case "dovecot":
		return apppassword.NewDovecotStore(storePath), fmt.Sprintf("Using Dovecot app password store (path: %s)", storePath), nil
	case "maddy":
		return apppassword.NewMaddyStore(storePath), fmt.Sprintf("Using Maddy app password store (path: %s)", storePath), nil
	case "postfix-dovecot":
		return apppassword.NewDovecotStore(storePath), fmt.Sprintf("Using Dovecot app password store (path: %s)", storePath), nil
	default:
		return nil, "", fmt.Errorf("unknown MAIL_SERVER_TYPE: %s (supported: stalwart, dovecot, maddy, postfix-dovecot)", mailServerType)
	}
}

func registerProfileRoutes(
	mux *http.ServeMux,
	handler *ProfileHandler,
	webUI *WebUIHandler,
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
	mux.HandleFunc("/qr/generate", handler.HandleQRGenerate)
	mux.HandleFunc("/qr/image", handler.HandleQRImage)

	if statusTmpl != nil {
		mux.HandleFunc("/status", handler.authMiddleware(status.HandleDashboard(aggregator, statusTmpl)))
	}
	mux.HandleFunc("/status/api", handler.authMiddleware(status.HandleStatusAPI(aggregator)))

	mux.HandleFunc("/devices", webUI.HandleDeviceList)
	mux.HandleFunc("/devices/add", webUI.HandleAddDevice)
	mux.HandleFunc("/devices/revoke", webUI.HandleRevokeDevice)
	mux.HandleFunc("/static/", webUI.ServeStatic)
}

func loadStatusTemplate() *template.Template {
	statusTmpl, err := template.New("status.html").Funcs(template.FuncMap{
		"mul": func(value int, multiplier float64) float64 {
			return float64(value) * multiplier
		},
	}).ParseFS(embedFS, "templates/status.html")
	if err != nil {
		log.Printf("WARNING: Could not load status template: %v (dashboard disabled)", err)
		return nil
	}
	return statusTmpl
}

func (r *profileRuntime) Run() error {
	ctx, cancel := context.WithCancel(context.Background())
	r.mu.Lock()
	r.cancel = cancel
	r.mu.Unlock()
	defer r.Close()

	if r.config.MonitorHealthcheckURL != "" {
		pinger := status.NewHealthchecksPinger(r.config.MonitorHealthcheckURL, 0)
		go pinger.Run(ctx, func() (*status.SystemStatus, error) {
			return r.aggregator.GetStatus(ctx)
		})
		log.Printf("Push monitoring enabled (URL: %s)", r.config.MonitorHealthcheckURL)
	}

	if r.notifier != nil {
		go r.runAlertLoop(ctx, r.alertInterval)
	}

	go delivery.StartLogIngestion(ctx, r.config.MonitorLogPath, r.deliveryTracker)

	serverErr := make(chan error, 1)
	go func() {
		log.Printf("Profile server listening on port %s", r.config.Port)
		if err := r.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			serverErr <- err
			return
		}
		serverErr <- nil
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(quit)

	select {
	case <-quit:
		log.Println("Shutting down server...")
	case <-ctx.Done():
		log.Println("Runtime context cancelled, shutting down server...")
	case err := <-serverErr:
		if err != nil {
			return fmt.Errorf("server error: %w", err)
		}
		return nil
	}

	return r.Close()
}

// Close cancels background monitoring loops and gracefully shuts down the HTTP server.
func (r *profileRuntime) Close() error {
	r.mu.Lock()
	cancel := r.cancel
	r.cancel = nil
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()

	if err := r.server.Shutdown(shutdownCtx); err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("server forced to shutdown: %w", err)
	}

	return nil
}

func newAlertNotifier(cfg profileRuntimeConfig) *alert.AlertNotifier {
	var channels []alert.AlertChannel
	if cfg.MonitorAlertEmail != "" {
		channels = append(channels, alert.NewEmailChannel(cfg.MonitorAlertEmail))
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

func (r *profileRuntime) runAlertLoop(ctx context.Context, interval time.Duration) {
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
			r.evaluateAndSendAlerts(ctx)
		}
	}
}

func (r *profileRuntime) evaluateAndSendAlerts(ctx context.Context) {
	if r.notifier == nil || r.aggregator == nil {
		return
	}
	sysStatus, err := r.aggregator.GetStatus(ctx)
	if err != nil || sysStatus == nil {
		return
	}

	var alerts []*alert.Alert
	if len(sysStatus.Certificates.Certificates) > 0 {
		alerts = append(alerts, alert.EvaluateCertExpiry(sysStatus.Certificates.DaysUntilExpiry, r.triggerConfig))
	}
	alerts = append(alerts, alert.EvaluateQueueHealth(sysStatus.Queue.Depth, sysStatus.Queue.Stuck, r.triggerConfig))
	if sysStatus.Delivery.Total > 0 {
		bounceRate := float64(sysStatus.Delivery.Bounced) / float64(sysStatus.Delivery.Total)
		alerts = append(alerts, alert.EvaluateDeliveryHealth(bounceRate, r.triggerConfig))
	}
	for _, check := range sysStatus.Health.Checks {
		if check.Name == "tunnel" {
			alerts = append(alerts, alert.EvaluateTunnelHealth(check.Status == "ok", r.triggerConfig))
			break
		}
	}

	for _, a := range alerts {
		if a == nil {
			continue
		}
		if err := r.notifier.Send(ctx, *a); err != nil {
			log.Printf("WARNING: Failed to send %s alert: %v", a.Type, err)
		}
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

// getEnv gets environment variable with fallback to default value.
func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

// getEnvInt gets environment variable as integer with fallback to default value.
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
