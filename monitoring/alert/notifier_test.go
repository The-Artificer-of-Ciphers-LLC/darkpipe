// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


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
	"strings"
	"testing"
	"time"

	"github.com/darkpipe/darkpipe/monitoring/status/healtheval"
)

// MockChannel is a test channel that records sent alerts.
type MockChannel struct {
	name  string
	alerts []Alert
	err   error
}

func (m *MockChannel) Name() string {
	return m.name
}

func (m *MockChannel) Send(ctx context.Context, alert Alert) error {
	m.alerts = append(m.alerts, alert)
	return m.err
}

func TestAlertNotifier_Send(t *testing.T) {
	ch1 := &MockChannel{name: "channel1"}
	ch2 := &MockChannel{name: "channel2"}
	limiter := NewRateLimiter(1 * time.Hour)
	notifier := NewAlertNotifier([]AlertChannel{ch1, ch2}, limiter)

	alert := Alert{
		Type:      AlertCertExpiry,
		Severity:  SeverityWarn,
		Title:     "Test Alert",
		Message:   "This is a test",
		Timestamp: time.Now(),
		Details:   map[string]string{"test": "value"},
	}

	err := notifier.Send(context.Background(), alert)
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}

	// Both channels should have received the alert
	if len(ch1.alerts) != 1 {
		t.Errorf("Expected 1 alert on channel1, got %d", len(ch1.alerts))
	}
	if len(ch2.alerts) != 1 {
		t.Errorf("Expected 1 alert on channel2, got %d", len(ch2.alerts))
	}
}

func TestAlertNotifier_RateLimiting(t *testing.T) {
	ch := &MockChannel{name: "test"}
	current := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	limiter := NewRateLimiterWithClock(100*time.Millisecond, func() time.Time { return current })
	notifier := NewAlertNotifier([]AlertChannel{ch}, limiter)

	alert := Alert{
		Type:      AlertCertExpiry,
		Severity:  SeverityWarn,
		Title:     "Test Alert",
		Message:   "Rate limit test",
		Timestamp: current,
	}

	// First send should succeed
	err := notifier.Send(context.Background(), alert)
	if err != nil {
		t.Fatalf("First send failed: %v", err)
	}
	if len(ch.alerts) != 1 {
		t.Errorf("Expected 1 alert after first send, got %d", len(ch.alerts))
	}

	// Second send (immediately) should be suppressed
	err = notifier.Send(context.Background(), alert)
	if err != nil {
		t.Fatalf("Second send failed: %v", err)
	}
	if len(ch.alerts) != 1 {
		t.Errorf("Expected 1 alert after rate-limited send, got %d", len(ch.alerts))
	}

	// Advance clock past dedup window
	current = current.Add(150 * time.Millisecond)

	// Third send should succeed
	err = notifier.Send(context.Background(), alert)
	if err != nil {
		t.Fatalf("Third send failed: %v", err)
	}
	if len(ch.alerts) != 2 {
		t.Errorf("Expected 2 alerts after dedup window, got %d", len(ch.alerts))
	}
}

func TestEmailChannel_Format(t *testing.T) {
	var capturedAddr, capturedFrom string
	var capturedTo []string
	var capturedMsg string

	ch := NewEmailChannel(EmailConfig{
		SMTPAddr: "smtp.example.com:587",
		From:     "alerts@example.com",
		To:       "admin@example.com",
		SendMail: func(addr string, a smtp.Auth, from string, to []string, msg []byte) error {
			capturedAddr = addr
			capturedFrom = from
			capturedTo = to
			capturedMsg = string(msg)
			return nil
		},
	})

	alert := Alert{
		Type:      AlertCertExpiry,
		Severity:  SeverityCritical,
		Title:     "Certificate Expiring Soon",
		Message:   "certificate expiry in critical window",
		Timestamp: time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC),
		Details: map[string]string{
			"rule_id":  "cert.expiry.critical",
			"severity": "unhealthy",
		},
	}

	if err := ch.Send(context.Background(), alert); err != nil {
		t.Fatalf("Send failed: %v", err)
	}

	if capturedAddr != "smtp.example.com:587" {
		t.Errorf("addr = %q, want smtp.example.com:587", capturedAddr)
	}
	if capturedFrom != "alerts@example.com" {
		t.Errorf("from = %q, want alerts@example.com", capturedFrom)
	}
	if len(capturedTo) != 1 || capturedTo[0] != "admin@example.com" {
		t.Errorf("to = %v, want [admin@example.com]", capturedTo)
	}
	for _, want := range []string{
		"From: alerts@example.com\r\n",
		"To: admin@example.com\r\n",
		"Subject: [DarkPipe critical] Certificate Expiring Soon\r\n",
		"certificate expiry in critical window",
		"  rule_id: cert.expiry.critical\n",
	} {
		if !strings.Contains(capturedMsg, want) {
			t.Errorf("message missing %q:\n%s", want, capturedMsg)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestWebhookChannel_Send(t *testing.T) {
	var receivedMethod, receivedContentType, receivedAlertHeader string
	var receivedAlert Alert

	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		receivedMethod = r.Method
		receivedContentType = r.Header.Get("Content-Type")
		receivedAlertHeader = r.Header.Get("X-DarkPipe-Alert")
		if err := json.NewDecoder(r.Body).Decode(&receivedAlert); err != nil {
			t.Fatalf("Failed to decode alert: %v", err)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader(nil)),
		}, nil
	})

	webhook := NewWebhookChannel("https://hooks.example.com/alert", WithRoundTripper(rt))
	sent := Alert{
		Type:      AlertCertExpiry,
		Severity:  SeverityCritical,
		Title:     "Certificate Expiring Soon",
		Message:   "certificate expiry in critical window",
		Timestamp: time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC),
	}

	if err := webhook.Send(context.Background(), sent); err != nil {
		t.Fatalf("Webhook Send failed: %v", err)
	}
	if receivedMethod != http.MethodPost {
		t.Errorf("method = %q, want POST", receivedMethod)
	}
	if receivedContentType != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", receivedContentType)
	}
	if receivedAlertHeader != string(AlertCertExpiry) {
		t.Errorf("X-DarkPipe-Alert = %q, want %q", receivedAlertHeader, AlertCertExpiry)
	}
	if receivedAlert.Title != sent.Title || receivedAlert.Severity != sent.Severity {
		t.Errorf("decoded alert mismatch: got %+v, want %+v", receivedAlert, sent)
	}

	// Non-2xx response should return an error.
	errRT := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusInternalServerError,
			Body:       io.NopCloser(bytes.NewReader(nil)),
		}, nil
	})
	failingWebhook := NewWebhookChannel("https://hooks.example.com/alert", WithRoundTripper(errRT))
	if err := failingWebhook.Send(context.Background(), sent); err == nil {
		t.Fatal("expected error on 500 status")
	}
}

func TestCLIFileChannel_Send(t *testing.T) {
	// Create temporary file
	tmpDir := t.TempDir()
	filePath := fmt.Sprintf("%s/alerts.json", tmpDir)

	channel := NewCLIFileChannel(filePath)

	alerts := []Alert{
		{
			Type:      AlertCertExpiry,
			Severity:  SeverityWarn,
			Title:     "Alert 1",
			Message:   "First alert",
			Timestamp: time.Now(),
			Details:   map[string]string{"index": "1"},
		},
		{
			Type:      AlertQueueBackup,
			Severity:  SeverityCritical,
			Title:     "Alert 2",
			Message:   "Second alert",
			Timestamp: time.Now(),
			Details:   map[string]string{"index": "2"},
		},
	}

	// Send both alerts
	for _, alert := range alerts {
		if err := channel.Send(context.Background(), alert); err != nil {
			t.Fatalf("Failed to send alert: %v", err)
		}
	}

	// Read and verify file contents (NDJSON format)
	data, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("Failed to read alert file: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("Expected 2 lines, got %d", len(lines))
	}

	// Verify each line is valid JSON
	for i, line := range lines {
		var alert Alert
		if err := json.Unmarshal([]byte(line), &alert); err != nil {
			t.Errorf("Line %d is not valid JSON: %v", i, err)
		}
	}
}

func TestAlertNotifier_DispatchEvaluation(t *testing.T) {
	ch := &MockChannel{name: "capture"}
	notifier := NewAlertNotifier([]AlertChannel{ch}, NewRateLimiter(time.Hour))

	eval := healtheval.Evaluation{
		Status: "unhealthy",
		Triggered: []healtheval.TriggeredRule{
			{ID: "cert.expiry.critical", Severity: "unhealthy", Reason: "certificate expiry in critical window"},
			{ID: "queue.depth.warn", Severity: "degraded", Reason: "queue depth above warning threshold"},
			{ID: "delivery.bounce.critical", Severity: "unhealthy", Reason: "bounce rate above critical threshold"},
			{ID: "tunnel.down", Severity: "unhealthy", Reason: "WireGuard/mTLS tunnel is not responding"},
			{ID: "health.check.warn", Severity: "degraded", Reason: "one or more health checks not ok"},
		},
	}

	if err := notifier.DispatchEvaluation(context.Background(), eval); err != nil {
		t.Fatalf("DispatchEvaluation failed: %v", err)
	}

	if len(ch.alerts) != 4 {
		t.Fatalf("expected 4 dispatched alerts, got %d: %+v", len(ch.alerts), ch.alerts)
	}

	want := []struct {
		alertType AlertType
		severity  Severity
	}{
		{AlertCertExpiry, SeverityCritical},
		{AlertQueueBackup, SeverityWarn},
		{AlertDeliveryFailure, SeverityCritical},
		{AlertTunnelDown, SeverityCritical},
	}
	for i, w := range want {
		if ch.alerts[i].Type != w.alertType || ch.alerts[i].Severity != w.severity {
			t.Errorf("alert[%d] = (%s, %s), want (%s, %s)",
				i, ch.alerts[i].Type, ch.alerts[i].Severity, w.alertType, w.severity)
		}
	}
}
