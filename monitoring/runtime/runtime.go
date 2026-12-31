// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package runtime provides the unified monitoring runtime that owns health probes,
// queue collection, delivery tracking, certificate lifecycle, alerting, and status aggregation.
package runtime

import (
	"context"
	"html/template"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/darkpipe/darkpipe/monitoring/alert"
	"github.com/darkpipe/darkpipe/monitoring/cert"
	"github.com/darkpipe/darkpipe/monitoring/delivery"
	"github.com/darkpipe/darkpipe/monitoring/health"
	"github.com/darkpipe/darkpipe/monitoring/queue"
	"github.com/darkpipe/darkpipe/monitoring/status"
	"github.com/darkpipe/darkpipe/monitoring/status/healtheval"
	thealth "github.com/darkpipe/darkpipe/transport/health"
)

// Config configures the monitoring runtime explicitly without hidden environment reads.
type Config struct {
	MailServerType      string
	MailServerHost      string
	Hostname            string
	CertPaths           []string
	CertRotationDays    int
	CertRenewalType     cert.RenewalType
	CertCheckInterval   time.Duration
	DeliveryHistorySize int
	LogPath             string
	HealthcheckURL      string
	HealthcheckInterval time.Duration
	AlertEmail          string
	AlertFrom           string
	SMTPAddr            string
	WebhookURL          string
	CLIAlertPath        string
	AlertInterval       time.Duration
	MonitorTunnel       bool
	Tunnel              health.TunnelConfig
	Policy              healtheval.Policy

	// Optional dependency injection seams (primarily for testing).
	QueueExecutor  queue.PostqueueExecutor
	CertRenewer    cert.Renewer
	CertReloader   cert.Reloader
	AlertChannels  []alert.AlertChannel
	StatusTemplate *template.Template
}

// LoadConfigFromEnv loads monitoring runtime configuration from environment variables.
func LoadConfigFromEnv() Config {
	mailServerType := os.Getenv("MAIL_SERVER_TYPE")
	hostname := getEnv("MAIL_HOSTNAME", "mail.example.com")
	rotationDays := getEnvInt("CERT_ROTATION_DAYS", cert.DefaultRotationDays)
	if _, err := cert.ValidateRotationDays(rotationDays); err != nil {
		log.Printf("WARNING: Invalid CERT_ROTATION_DAYS (%v), using default %d", err, cert.DefaultRotationDays)
		rotationDays = cert.DefaultRotationDays
	}

	transportType := os.Getenv("TRANSPORT_TYPE")
	wgDevice := os.Getenv("WG_DEVICE_NAME")
	mtlsServer := os.Getenv("MTLS_SERVER")
	monitorTunnel := wgDevice != "" || mtlsServer != "" || transportType != ""

	return Config{
		MailServerType:      mailServerType,
		MailServerHost:      resolveMailServerHost(os.Getenv("MAIL_SERVER_HOST"), mailServerType),
		Hostname:            hostname,
		CertPaths:           splitEnvPaths(os.Getenv("MONITOR_CERT_PATHS")),
		CertRotationDays:    rotationDays,
		CertRenewalType:     cert.RenewalType(getEnv("CERT_RENEWAL_TYPE", string(cert.LetsEncrypt))),
		CertCheckInterval:   12 * time.Hour,
		DeliveryHistorySize: getEnvInt("MONITOR_DELIVERY_HISTORY", delivery.DefaultHistorySize),
		LogPath:             getEnv("MONITOR_LOG_PATH", "/var/log/mail.log"),
		HealthcheckURL:      os.Getenv("MONITOR_HEALTHCHECK_URL"),
		HealthcheckInterval: 5 * time.Minute,
		AlertEmail:          os.Getenv("MONITOR_ALERT_EMAIL"),
		AlertFrom:           getEnv("MONITOR_ALERT_FROM", "darkpipe@localhost"),
		SMTPAddr:            getEnv("MONITOR_SMTP_ADDR", "localhost:25"),
		WebhookURL:          os.Getenv("MONITOR_WEBHOOK_URL"),
		CLIAlertPath:        getEnv("MONITOR_CLI_ALERT_PATH", alert.DefaultCLIAlertPath),
		AlertInterval:       5 * time.Minute,
		MonitorTunnel:       monitorTunnel,
		Tunnel: health.TunnelConfig{
			TransportType: transportType,
			WireGuard: thealth.WireGuardConfig{
				DeviceName:      wgDevice,
				MaxHandshakeAge: 5 * time.Minute,
			},
			MTLS: thealth.MTLSConfig{
				ServerAddr: mtlsServer,
				CACertPath: os.Getenv("MTLS_CA_CERT"),
				CertPath:   os.Getenv("MTLS_CLIENT_CERT"),
				KeyPath:    os.Getenv("MTLS_CLIENT_KEY"),
			},
		},
	}
}

// Runtime owns all monitoring subsystems and their background lifecycles.
type Runtime struct {
	config          Config
	healthChecker   *health.Checker
	queueCollector  *queue.Collector
	deliveryTracker *delivery.DeliveryTracker
	certWatcher     *cert.CertWatcher
	certLifecycle   *cert.LifecycleManager
	aggregator      *status.StatusAggregator
	notifier        *alert.AlertNotifier
	pinger          *status.HealthchecksPinger
}

// New constructs a Runtime with a single shared CertWatcher, LifecycleManager,
// health probes, queue collector, delivery tracker, alert notifier, and status aggregator.
func New(cfg Config) (*Runtime, error) {
	if cfg.DeliveryHistorySize <= 0 {
		cfg.DeliveryHistorySize = delivery.DefaultHistorySize
	}
	if cfg.CertCheckInterval <= 0 {
		cfg.CertCheckInterval = 12 * time.Hour
	}
	if cfg.AlertInterval <= 0 {
		cfg.AlertInterval = 5 * time.Minute
	}
	if cfg.CertRenewalType == "" {
		cfg.CertRenewalType = cert.LetsEncrypt
	}
	if cfg.CLIAlertPath == "" {
		cfg.CLIAlertPath = alert.DefaultCLIAlertPath
	}

	certWatcher, err := cert.NewCertWatcherWithRotation(cfg.CertPaths, cfg.CertRotationDays)
	if err != nil {
		return nil, err
	}

	renewer := cfg.CertRenewer
	if renewer == nil {
		renewer = cert.RetryRenewer{}
	}
	reloader := cfg.CertReloader
	if reloader == nil {
		reloader = cert.NewServiceReloader(cert.DefaultServices())
	}
	certLifecycle := cert.NewLifecycleManager(certWatcher, renewer, reloader)

	healthChecker := health.NewChecker()
	healthChecker.RegisterCheck("postfix", health.NewPostfixChecker(cfg.MailServerHost))
	healthChecker.RegisterCheck("imap", health.NewIMAPChecker(cfg.MailServerHost))
	if cfg.MonitorTunnel {
		healthChecker.RegisterCheck("tunnel", health.NewTunnelChecker(cfg.Tunnel))
	}

	queueCollector := queue.NewCollector(cfg.QueueExecutor, cfg.MailServerType)
	deliveryTracker := delivery.NewDeliveryTracker(cfg.DeliveryHistorySize)

	aggregator := status.NewStatusAggregatorWithPolicy(
		healthChecker,
		queueCollector.GetQueueStats,
		deliveryTracker,
		certWatcher,
		cfg.Policy,
	)

	notifier := buildAlertNotifier(cfg)

	var pinger *status.HealthchecksPinger
	if cfg.HealthcheckURL != "" {
		pinger = status.NewHealthchecksPinger(cfg.HealthcheckURL, cfg.HealthcheckInterval)
	}

	return &Runtime{
		config:          cfg,
		healthChecker:   healthChecker,
		queueCollector:  queueCollector,
		deliveryTracker: deliveryTracker,
		certWatcher:     certWatcher,
		certLifecycle:   certLifecycle,
		aggregator:      aggregator,
		notifier:        notifier,
		pinger:          pinger,
	}, nil
}

// Config returns the resolved runtime configuration.
func (r *Runtime) Config() Config { return r.config }

// HealthChecker returns the health checker.
func (r *Runtime) HealthChecker() *health.Checker { return r.healthChecker }

// QueueCollector returns the queue collector.
func (r *Runtime) QueueCollector() *queue.Collector { return r.queueCollector }

// DeliveryTracker returns the delivery tracker.
func (r *Runtime) DeliveryTracker() *delivery.DeliveryTracker { return r.deliveryTracker }

// CertWatcher returns the shared certificate watcher.
func (r *Runtime) CertWatcher() *cert.CertWatcher { return r.certWatcher }

// CertLifecycle returns the certificate lifecycle manager.
func (r *Runtime) CertLifecycle() *cert.LifecycleManager { return r.certLifecycle }

// Aggregator returns the status aggregator.
func (r *Runtime) Aggregator() *status.StatusAggregator { return r.aggregator }

// Notifier returns the alert notifier, or nil if no alert channels are configured.
func (r *Runtime) Notifier() *alert.AlertNotifier { return r.notifier }

// GetStatus collects a full system status snapshot.
func (r *Runtime) GetStatus(ctx context.Context) (*status.SystemStatus, error) {
	return r.aggregator.GetStatus(ctx)
}

// LivenessHandler returns the HTTP handler for /health/live.
func (r *Runtime) LivenessHandler() http.HandlerFunc {
	return health.LivenessHandler(r.healthChecker)
}

// ReadinessHandler returns the HTTP handler for /health/ready.
func (r *Runtime) ReadinessHandler() http.HandlerFunc {
	return health.ReadinessHandler(r.healthChecker)
}

// DashboardHandler returns the HTTP handler for /status.
func (r *Runtime) DashboardHandler(tmpl *template.Template) http.HandlerFunc {
	if tmpl == nil {
		tmpl = r.config.StatusTemplate
	}
	return status.HandleDashboard(r.aggregator, tmpl)
}

// StatusAPIHandler returns the HTTP handler for /status/api.
func (r *Runtime) StatusAPIHandler() http.HandlerFunc {
	return status.HandleStatusAPI(r.aggregator)
}

// RegisterHandlers mounts /health/live, /health/ready, /status, and /status/api on mux.
// If wrapStatusAuth is non-nil, /status and /status/api are wrapped with it.
func (r *Runtime) RegisterHandlers(mux *http.ServeMux, wrapStatusAuth func(http.HandlerFunc) http.HandlerFunc, statusTmpl *template.Template) {
	mux.HandleFunc("/health/live", r.LivenessHandler())
	mux.HandleFunc("/health/ready", r.ReadinessHandler())

	dash := r.DashboardHandler(statusTmpl)
	api := r.StatusAPIHandler()
	if wrapStatusAuth != nil {
		dash = wrapStatusAuth(dash)
		api = wrapStatusAuth(api)
	}
	mux.HandleFunc("/status", dash)
	mux.HandleFunc("/status/api", api)
}

// Run starts background monitoring loops (cert lifecycle, push pinger, alert loop,
// and log ingestion) and returns once ctx is cancelled.
func (r *Runtime) Run(ctx context.Context) {
	if len(r.config.CertPaths) > 0 && r.certLifecycle != nil {
		rotationDays := r.certWatcher.RotationDays()
		go cert.StartLifecycleLoop(ctx, r.certLifecycle, r.config.CertPaths, func(path string) cert.RotatorConfig {
			return cert.RotatorConfig{
				CertName:     r.config.Hostname,
				RenewalType:  r.config.CertRenewalType,
				CertPath:     path,
				RotationDays: rotationDays,
			}
		}, r.config.CertCheckInterval)
	}

	if r.pinger != nil {
		go r.pinger.Run(ctx, func() (*status.SystemStatus, error) {
			return r.aggregator.GetStatus(ctx)
		})
		log.Printf("Push monitoring enabled (URL: %s)", r.config.HealthcheckURL)
	}

	if r.notifier != nil {
		go r.runAlertLoop(ctx)
	}

	if r.config.LogPath != "" {
		go delivery.StartLogIngestion(ctx, r.config.LogPath, r.deliveryTracker)
	}
}

// EvaluateAndAlert evaluates current system status and dispatches any triggered alerts.
func (r *Runtime) EvaluateAndAlert(ctx context.Context) {
	if r.notifier == nil || r.aggregator == nil {
		return
	}
	sysStatus, err := r.aggregator.GetStatus(ctx)
	if err != nil || sysStatus == nil {
		return
	}
	if err := r.notifier.DispatchEvaluation(ctx, sysStatus.Evaluation()); err != nil {
		log.Printf("WARNING: Failed to dispatch alerts: %v", err)
	}
}

// RunStatusCommand executes the `darkpipe status` CLI command wired through monitoring/runtime.
func RunStatusCommand(args []string) {
	cfg := LoadConfigFromEnv()
	rt, err := New(cfg)
	if err != nil {
		status.RunStatusCommandWithFetcher(args, nil, cfg.CLIAlertPath)
		return
	}
	status.RunStatusCommandWithFetcher(args, rt.GetStatus, cfg.CLIAlertPath)
}

func (r *Runtime) runAlertLoop(ctx context.Context) {
	ticker := time.NewTicker(r.config.AlertInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.EvaluateAndAlert(ctx)
		}
	}
}

func buildAlertNotifier(cfg Config) *alert.AlertNotifier {
	channels := make([]alert.AlertChannel, 0, 3+len(cfg.AlertChannels))
	channels = append(channels, cfg.AlertChannels...)

	if cfg.AlertEmail != "" {
		smtpAddr := cfg.SMTPAddr
		if smtpAddr == "" {
			smtpAddr = "localhost:25"
		}
		from := cfg.AlertFrom
		if from == "" {
			from = "darkpipe@localhost"
		}
		channels = append(channels, alert.NewEmailChannel(alert.EmailConfig{
			SMTPAddr: smtpAddr,
			From:     from,
			To:       cfg.AlertEmail,
		}))
	}
	if cfg.WebhookURL != "" {
		channels = append(channels, alert.NewWebhookChannel(cfg.WebhookURL))
	}
	if cfg.CLIAlertPath != "" {
		channels = append(channels, alert.NewCLIFileChannel(cfg.CLIAlertPath))
	}
	if len(channels) == 0 {
		return nil
	}
	return alert.NewAlertNotifier(channels, alert.NewRateLimiter(0))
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

func splitEnvPaths(val string) []string {
	if strings.TrimSpace(val) == "" {
		return nil
	}
	parts := strings.Split(val, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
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
