// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


// Package alert provides multi-channel alerting with rate limiting for DarkPipe monitoring events.
package alert

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/smtp"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/darkpipe/darkpipe/monitoring/status/healtheval"
)

// Severity represents the urgency level of an alert.
type Severity string

const (
	SeverityWarn     Severity = "warn"
	SeverityCritical Severity = "critical"
)

// AlertType categorizes the source of an alert.
type AlertType string

const (
	AlertCertExpiry       AlertType = "cert_expiry"
	AlertQueueBackup      AlertType = "queue_backup"
	AlertDeliveryFailure  AlertType = "delivery_failure"
	AlertTunnelDown       AlertType = "tunnel_down"
)

// Alert represents a monitoring alert event.
type Alert struct {
	Type      AlertType         `json:"type"`
	Severity  Severity          `json:"severity"`
	Title     string            `json:"title"`
	Message   string            `json:"message"`
	Timestamp time.Time         `json:"timestamp"`
	Details   map[string]string `json:"details"`
}

// AlertChannel is the interface for alert notification backends.
type AlertChannel interface {
	Send(ctx context.Context, alert Alert) error
	Name() string
}

// SendMailFunc sends an email via SMTP. Defaults to net/smtp.SendMail.
type SendMailFunc func(addr string, a smtp.Auth, from string, to []string, msg []byte) error

// EmailConfig configures SMTP email alert delivery.
type EmailConfig struct {
	SMTPAddr string
	From     string
	To       string
	SendMail SendMailFunc
}

// EmailChannel sends alerts via SMTP.
type EmailChannel struct {
	config   EmailConfig
	sendMail SendMailFunc
}

// NewEmailChannel creates an email notification channel with explicit SMTP config.
func NewEmailChannel(cfg EmailConfig) *EmailChannel {
	sendMail := cfg.SendMail
	if sendMail == nil {
		sendMail = smtp.SendMail
	}
	return &EmailChannel{
		config:   cfg,
		sendMail: sendMail,
	}
}

func (e *EmailChannel) Name() string {
	return "email"
}

func (e *EmailChannel) Send(ctx context.Context, alert Alert) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if e.config.SMTPAddr == "" {
		return fmt.Errorf("SMTP address not configured")
	}
	if e.config.From == "" {
		return fmt.Errorf("sender email not configured")
	}
	if e.config.To == "" {
		return fmt.Errorf("admin email not configured")
	}

	msg := e.formatMessage(alert)
	if err := e.sendMail(e.config.SMTPAddr, nil, e.config.From, []string{e.config.To}, []byte(msg)); err != nil {
		return fmt.Errorf("smtp send failed: %w", err)
	}

	return nil
}

func (e *EmailChannel) formatMessage(alert Alert) string {
	subject := fmt.Sprintf("[DarkPipe %s] %s", alert.Severity, alert.Title)

	var body strings.Builder
	fmt.Fprintf(&body, "Alert: %s\nSeverity: %s\nTime: %s\n\n%s\n",
		alert.Title, alert.Severity, alert.Timestamp.Format(time.RFC3339), alert.Message)

	if len(alert.Details) > 0 {
		body.WriteString("\nDetails:\n")
		keys := make([]string, 0, len(alert.Details))
		for k := range alert.Details {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&body, "  %s: %s\n", k, alert.Details[k])
		}
	}

	return fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s",
		e.config.From, e.config.To, subject, body.String())
}

// WebhookOption configures optional behavior on WebhookChannel.
type WebhookOption func(*WebhookChannel)

// WithHTTPClient sets a custom HTTP client for webhook requests.
func WithHTTPClient(client *http.Client) WebhookOption {
	return func(w *WebhookChannel) {
		if client != nil {
			w.client = client
		}
	}
}

// WithRoundTripper configures the webhook HTTP client to use a custom RoundTripper.
func WithRoundTripper(rt http.RoundTripper) WebhookOption {
	return func(w *WebhookChannel) {
		if rt != nil {
			if w.client == nil {
				w.client = &http.Client{Timeout: 10 * time.Second}
			}
			w.client.Transport = rt
		}
	}
}

// WebhookChannel sends alerts via HTTP POST to a webhook URL.
type WebhookChannel struct {
	url    string
	client *http.Client
}

// NewWebhookChannel creates a webhook notification channel.
func NewWebhookChannel(url string, opts ...WebhookOption) *WebhookChannel {
	w := &WebhookChannel{
		url:    url,
		client: &http.Client{Timeout: 10 * time.Second},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(w)
		}
	}
	return w
}

func (w *WebhookChannel) Name() string {
	return "webhook"
}

func (w *WebhookChannel) Send(ctx context.Context, alert Alert) error {
	if w.url == "" {
		return fmt.Errorf("webhook URL not configured")
	}

	payload, err := json.Marshal(alert)
	if err != nil {
		return fmt.Errorf("failed to marshal alert: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.url, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("failed to create webhook request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-DarkPipe-Alert", string(alert.Type))

	resp, err := w.client.Do(req)
	if err != nil {
		return fmt.Errorf("webhook POST failed: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook POST failed with status %d", resp.StatusCode)
	}

	return nil
}

// CLIFileChannel writes alerts to a file for CLI consumption.
type CLIFileChannel struct {
	filePath string
}

// NewCLIFileChannel creates a CLI file notification channel.
// filePath can be provided directly or via MONITOR_CLI_ALERT_PATH env var.
// Default: /data/monitoring/cli-alerts.json
func NewCLIFileChannel(filePath string) *CLIFileChannel {
	if filePath == "" {
		filePath = os.Getenv("MONITOR_CLI_ALERT_PATH")
	}
	if filePath == "" {
		filePath = "/data/monitoring/cli-alerts.json"
	}
	return &CLIFileChannel{filePath: filePath}
}

func (c *CLIFileChannel) Name() string {
	return "cli-file"
}

func (c *CLIFileChannel) Send(ctx context.Context, alert Alert) error {
	// Ensure directory exists
	dir := filepath.Dir(c.filePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("failed to create alert directory: %w", err)
	}

	// Open file in append mode
	file, err := os.OpenFile(c.filePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return fmt.Errorf("failed to open alert file: %w", err)
	}
	defer file.Close()

	// Write alert as NDJSON (newline-delimited JSON)
	encoder := json.NewEncoder(file)
	if err := encoder.Encode(alert); err != nil {
		return fmt.Errorf("failed to write alert: %w", err)
	}

	return nil
}

// AlertNotifier dispatches alerts to multiple channels with rate limiting.
type AlertNotifier struct {
	channels    []AlertChannel
	rateLimiter *RateLimiter
}

// NewAlertNotifier creates a new multi-channel alert notifier.
func NewAlertNotifier(channels []AlertChannel, limiter *RateLimiter) *AlertNotifier {
	return &AlertNotifier{
		channels:    channels,
		rateLimiter: limiter,
	}
}

// Send dispatches an alert to all configured channels.
// Rate-limited alerts are suppressed (logged but not dispatched).
// Errors from individual channels are collected but do not stop other channels.
func (a *AlertNotifier) Send(ctx context.Context, alert Alert) error {
	// Check rate limiter
	if a.rateLimiter != nil && !a.rateLimiter.ShouldSend(string(alert.Type)) {
		// Alert suppressed due to rate limiting
		return nil
	}

	// Fan-out to all channels (collect errors like Phase 2 MultiNotifier pattern)
	var firstErr error
	for _, channel := range a.channels {
		if err := channel.Send(ctx, alert); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s channel failed: %w", channel.Name(), err)
			}
			// Continue to other channels even on error
		}
	}

	return firstErr
}

// DispatchEvaluation converts triggered rules from a health evaluation into typed
// alerts and dispatches each through the notifier.
func (a *AlertNotifier) DispatchEvaluation(ctx context.Context, eval healtheval.Evaluation) error {
	var firstErr error
	now := time.Now()
	for _, rule := range eval.Triggered {
		alert, ok := alertFromRule(rule, now)
		if !ok {
			continue
		}
		if err := a.Send(ctx, alert); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func alertFromRule(rule healtheval.TriggeredRule, now time.Time) (Alert, bool) {
	sev := SeverityWarn
	if rule.Severity == "unhealthy" {
		sev = SeverityCritical
	}

	var alertType AlertType
	var title string
	switch rule.ID {
	case "cert.expiry.critical", "cert.expiry.warn":
		alertType = AlertCertExpiry
		title = "Certificate Expiring Soon"
	case "queue.stuck":
		alertType = AlertQueueBackup
		title = "Queue Messages Stuck"
	case "queue.depth.critical":
		alertType = AlertQueueBackup
		title = "Queue Depth Critical"
	case "queue.depth.warn":
		alertType = AlertQueueBackup
		title = "Queue Depth Elevated"
	case "delivery.bounce.critical":
		alertType = AlertDeliveryFailure
		title = "High Delivery Failure Rate"
	case "tunnel.down":
		alertType = AlertTunnelDown
		title = "Tunnel Connection Down"
	default:
		return Alert{}, false
	}

	return Alert{
		Type:      alertType,
		Severity:  sev,
		Title:     title,
		Message:   rule.Reason,
		Timestamp: now,
		Details: map[string]string{
			"rule_id":  rule.ID,
			"severity": rule.Severity,
		},
	}, true
}
