// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/darkpipe/darkpipe/monitoring/alert"
	"github.com/darkpipe/darkpipe/monitoring/delivery"
	"github.com/darkpipe/darkpipe/monitoring/health"
	"github.com/darkpipe/darkpipe/monitoring/status"
	"github.com/darkpipe/darkpipe/monitoring/status/healtheval"
)

type mockExecutor struct {
	output []byte
	err    error
}

func (m *mockExecutor) Execute() ([]byte, error) { return m.output, m.err }

type captureChannel struct {
	mu     sync.Mutex
	alerts []alert.Alert
}

func (c *captureChannel) Name() string { return "capture" }

func (c *captureChannel) Send(_ context.Context, a alert.Alert) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.alerts = append(c.alerts, a)
	return nil
}

func (c *captureChannel) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.alerts)
}

func TestNew_InvalidRotationDays(t *testing.T) {
	t.Parallel()

	_, err := New(Config{
		CertRotationDays: 45,
	})
	if err == nil {
		t.Fatal("expected error for invalid CertRotationDays 45, got nil")
	}
}

func TestNew_SharesCertWatcherAndConfiguresPolicy(t *testing.T) {
	t.Parallel()

	rt, err := New(Config{
		MailServerType:      "stalwart",
		MailServerHost:      "127.0.0.1",
		CertRotationDays:    30,
		DeliveryHistorySize: 25,
		CLIAlertPath:        filepath.Join(t.TempDir(), "cli-alerts.json"),
		QueueExecutor:       &mockExecutor{},
		Policy: healtheval.Policy{
			BounceRateCritical: 0.25,
		},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	if rt.CertWatcher().RotationDays() != 30 {
		t.Errorf("RotationDays = %d, want 30", rt.CertWatcher().RotationDays())
	}

	// Record 1 bounce out of 2 deliveries (50% > 25% policy threshold).
	rt.DeliveryTracker().Record(&delivery.LogEntry{Status: "delivered", Timestamp: time.Now()})
	rt.DeliveryTracker().Record(&delivery.LogEntry{Status: "bounced", Timestamp: time.Now()})

	st, err := rt.GetStatus(context.Background())
	if err != nil {
		t.Fatalf("GetStatus failed: %v", err)
	}
	if st.OverallStatus != "unhealthy" {
		t.Errorf("OverallStatus = %q, want unhealthy", st.OverallStatus)
	}
}

func TestRuntime_HandlersAndTunnelProbe(t *testing.T) {
	t.Parallel()

	rt, err := New(Config{
		MailServerType: "stalwart",
		MailServerHost: "127.0.0.1",
		MonitorTunnel:  true,
		Tunnel: health.TunnelConfig{
			TransportType: "unknown-proto",
		},
		CLIAlertPath:  filepath.Join(t.TempDir(), "cli-alerts.json"),
		QueueExecutor: &mockExecutor{},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	mux := http.NewServeMux()
	rt.RegisterHandlers(mux, nil, nil)

	liveReq := httptest.NewRequest(http.MethodGet, "/health/live", nil)
	liveRec := httptest.NewRecorder()
	mux.ServeHTTP(liveRec, liveReq)
	if liveRec.Code != http.StatusOK {
		t.Errorf("/health/live status = %d, want 200", liveRec.Code)
	}

	apiReq := httptest.NewRequest(http.MethodGet, "/status/api", nil)
	apiRec := httptest.NewRecorder()
	mux.ServeHTTP(apiRec, apiReq)
	if apiRec.Code != http.StatusOK {
		t.Fatalf("/status/api status = %d, want 200", apiRec.Code)
	}

	var st status.SystemStatus
	if err := json.NewDecoder(apiRec.Body).Decode(&st); err != nil {
		t.Fatalf("decode /status/api: %v", err)
	}

	var foundTunnel bool
	for _, c := range st.Health.Checks {
		if c.Name == "tunnel" {
			foundTunnel = true
			if c.Status != "error" {
				t.Errorf("tunnel check status = %q, want error", c.Status)
			}
		}
	}
	if !foundTunnel {
		t.Error("expected tunnel check in /status/api output")
	}
}

func TestRuntime_EvaluateAndAlert(t *testing.T) {
	t.Parallel()

	ch := &captureChannel{}
	rt, err := New(Config{
		MailServerType: "stalwart",
		MailServerHost: "127.0.0.1",
		MonitorTunnel:  true,
		Tunnel: health.TunnelConfig{
			TransportType: "unknown-proto",
		},
		CLIAlertPath:  filepath.Join(t.TempDir(), "cli-alerts.json"),
		QueueExecutor: &mockExecutor{},
		AlertChannels: []alert.AlertChannel{ch},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	rt.EvaluateAndAlert(context.Background())
	if ch.count() == 0 {
		t.Error("expected at least one alert to be dispatched for failing tunnel")
	}
}
