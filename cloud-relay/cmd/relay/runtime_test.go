// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/darkpipe/darkpipe/cloud-relay/relay/config"
	"github.com/darkpipe/darkpipe/cloud-relay/relay/ephemeral"
	"github.com/darkpipe/darkpipe/cloud-relay/relay/forward"
	"github.com/darkpipe/darkpipe/cloud-relay/relay/notify"
	"github.com/darkpipe/darkpipe/cloud-relay/relay/queue"
)

func TestNewRelayRuntime_WireGuardWithoutQueue(t *testing.T) {
	cfg := testRelayConfig()
	cfg.TransportType = "wireguard"
	cfg.QueueEnabled = false

	wireGuardForwarder := &fakeForwarder{name: "wireguard"}
	server := &fakeRelayServer{}
	var serverForwarder forward.Forwarder

	runtime, err := newRelayRuntimeWithFactories(cfg, relayRuntimeFactories{
		newWireGuard: func(homeAddr string) forward.Forwarder {
			if homeAddr != cfg.HomeDeviceAddr {
				t.Fatalf("homeAddr = %q, want %q", homeAddr, cfg.HomeDeviceAddr)
			}
			return wireGuardForwarder
		},
		newSMTPServer: func(forwarder forward.Forwarder, cfg *config.Config) relayServer {
			serverForwarder = forwarder
			return server
		},
	})
	if err != nil {
		t.Fatalf("newRelayRuntimeWithFactories() error: %v", err)
	}

	if serverForwarder != wireGuardForwarder {
		t.Fatal("server did not receive the WireGuard forwarder directly")
	}

	if err := runtime.ListenAndServe(); err != nil {
		t.Fatalf("ListenAndServe() error: %v", err)
	}
	if !server.listened {
		t.Fatal("server was not started")
	}

	if err := runtime.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	if !wireGuardForwarder.closed {
		t.Fatal("transport forwarder was not closed")
	}
}

func TestNewRelayRuntime_MTLSQueueAndOverflowAssembly(t *testing.T) {
	cfg := testRelayConfig()
	cfg.TransportType = "mtls"
	cfg.QueueEnabled = true
	cfg.QueueKeyPath = "/queue/key"
	cfg.QueueMaxRAMBytes = 64 * 1024 * 1024
	cfg.QueueMaxMessages = 42
	cfg.QueueTTLHours = 12
	cfg.QueueSnapshotPath = "/queue/snapshot.json"
	cfg.OverflowEnabled = true
	cfg.OverflowEndpoint = "s3.example.test"
	cfg.OverflowAccessKey = "access"
	cfg.OverflowSecretKey = "secret"
	cfg.OverflowBucket = "bucket"
	cfg.OverflowUseSSL = true

	mtlsForwarder := &fakeForwarder{name: "mtls"}
	queuedForwarder := &fakeForwarder{name: "queued"}
	server := &fakeRelayServer{}
	msgQueue := &queue.MessageQueue{}
	var queueCfg queue.QueueConfig
	var serverForwarder forward.Forwarder
	var processorCtx context.Context
	var processorInterval time.Duration

	runtime, err := newRelayRuntimeWithFactories(cfg, relayRuntimeFactories{
		newMTLSForwarder: func(caCert, clientCert, clientKey, homeAddr string) (forward.Forwarder, error) {
			if caCert != cfg.CACertPath || clientCert != cfg.ClientCertPath || clientKey != cfg.ClientKeyPath || homeAddr != cfg.HomeDeviceAddr {
				t.Fatalf("mTLS factory received unexpected config")
			}
			return mtlsForwarder, nil
		},
		newMessageQueue: func(cfg queue.QueueConfig) (*queue.MessageQueue, error) {
			queueCfg = cfg
			return msgQueue, nil
		},
		newOverflowStorage: func(endpoint, accessKey, secretKey, bucket string, useSSL bool) (*queue.OverflowStorage, error) {
			if endpoint != cfg.OverflowEndpoint || accessKey != cfg.OverflowAccessKey || secretKey != cfg.OverflowSecretKey || bucket != cfg.OverflowBucket || useSSL != cfg.OverflowUseSSL {
				t.Fatalf("overflow factory received unexpected config")
			}
			return nil, nil
		},
		newQueuedForwarder: func(transport forward.Forwarder, q *queue.MessageQueue, enabled bool) forward.Forwarder {
			if transport != mtlsForwarder {
				t.Fatal("queued forwarder did not receive mTLS transport")
			}
			if q != msgQueue {
				t.Fatal("queued forwarder did not receive assembled queue")
			}
			if !enabled {
				t.Fatal("queued forwarder was not enabled")
			}
			return queuedForwarder
		},
		startProcessor: func(ctx context.Context, q *queue.MessageQueue, transport forward.Forwarder, interval time.Duration) {
			if q != msgQueue {
				t.Fatal("processor did not receive assembled queue")
			}
			if transport != mtlsForwarder {
				t.Fatal("processor did not receive mTLS transport")
			}
			processorCtx = ctx
			processorInterval = interval
		},
		newSMTPServer: func(forwarder forward.Forwarder, cfg *config.Config) relayServer {
			serverForwarder = forwarder
			return server
		},
	})
	if err != nil {
		t.Fatalf("newRelayRuntimeWithFactories() error: %v", err)
	}

	if queueCfg.KeyPath != cfg.QueueKeyPath || queueCfg.MaxRAMBytes != cfg.QueueMaxRAMBytes || queueCfg.MaxMessages != cfg.QueueMaxMessages || queueCfg.TTLHours != cfg.QueueTTLHours || queueCfg.SnapshotPath != cfg.QueueSnapshotPath {
		t.Fatalf("queue config = %+v, want values from relay config", queueCfg)
	}
	if serverForwarder != queuedForwarder {
		t.Fatal("server did not receive queued forwarder")
	}
	if processorInterval != 30*time.Second {
		t.Fatalf("processor interval = %s, want 30s", processorInterval)
	}

	if err := runtime.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown() error: %v", err)
	}
	if !server.shutdown {
		t.Fatal("server was not shut down")
	}
	if processorCtx == nil || processorCtx.Err() == nil {
		t.Fatal("processor context was not canceled")
	}
	if err := runtime.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	if !queuedForwarder.closed {
		t.Fatal("active queued forwarder was not closed on runtime.Close()")
	}
}

func TestNewRelayRuntime_ClosesQueueAndRestoresSnapshot(t *testing.T) {
	tempDir := t.TempDir()
	snapshotPath := filepath.Join(tempDir, "queue-state", "snapshot.json")
	keyPath := filepath.Join(tempDir, "queue-state", "identity")

	// Write a snapshot with an overflow message on disk
	if err := os.MkdirAll(filepath.Dir(snapshotPath), 0700); err != nil {
		t.Fatalf("MkdirAll() error: %v", err)
	}
	snapJSON := `{
  "created_at": "2026-12-03T00:00:00Z",
  "messages": [
    {
      "id": "<restored@example.com>",
      "from": "sender@example.com",
      "to": ["rcpt@example.com"],
      "enqueued_at": "2026-12-03T00:00:00Z",
      "checksum": 12345,
      "size": 128,
      "in_overflow": true,
      "overflow_key": "darkpipe/queue/abc123"
    }
  ]
}`
	if err := os.WriteFile(snapshotPath, []byte(snapJSON), 0600); err != nil {
		t.Fatalf("WriteFile(snapshot) error: %v", err)
	}

	cfg := testRelayConfig()
	cfg.TransportType = "wireguard"
	cfg.QueueEnabled = true
	cfg.QueueKeyPath = keyPath
	cfg.QueueSnapshotPath = snapshotPath

	var assembledQueue *queue.MessageQueue
	runtime, err := newRelayRuntimeWithFactories(cfg, relayRuntimeFactories{
		newWireGuard: func(homeAddr string) forward.Forwarder {
			return &fakeForwarder{name: "wireguard"}
		},
		startProcessor: func(ctx context.Context, q *queue.MessageQueue, transport forward.Forwarder, interval time.Duration) {
			assembledQueue = q
		},
		newSMTPServer: func(forwarder forward.Forwarder, cfg *config.Config) relayServer {
			return &fakeRelayServer{}
		},
	})
	if err != nil {
		t.Fatalf("newRelayRuntimeWithFactories() error: %v", err)
	}

	if assembledQueue == nil {
		t.Fatal("assembledQueue is nil")
	}
	if assembledQueue.Len() != 1 {
		t.Fatalf("assembledQueue.Len() = %d, want 1 restored message", assembledQueue.Len())
	}

	// Remove snapshot and verify Close() writes a fresh snapshot via MessageQueue.Close()
	if err := os.Remove(snapshotPath); err != nil {
		t.Fatalf("Remove(snapshot) error: %v", err)
	}
	if err := runtime.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	if _, err := os.Stat(snapshotPath); err != nil {
		t.Fatalf("snapshot not written on runtime.Close(): %v", err)
	}
}

func TestNewRelayRuntime_StrictModeWarningsDoNotFailAssembly(t *testing.T) {
	cfg := testRelayConfig()
	cfg.StrictModeEnabled = true
	cfg.QueueEnabled = false

	runtime, err := newRelayRuntimeWithFactories(cfg, relayRuntimeFactories{
		newStrictMode: func(enabled bool) strictMode {
			if !enabled {
				t.Fatal("strict mode was not enabled")
			}
			return &fakeStrictMode{
				generateErr: errors.New("generate failed"),
				applyErr:    errors.New("apply failed"),
			}
		},
		newWireGuard: func(homeAddr string) forward.Forwarder {
			return &fakeForwarder{name: "wireguard"}
		},
		newSMTPServer: func(forwarder forward.Forwarder, cfg *config.Config) relayServer {
			return &fakeRelayServer{}
		},
	})
	if err != nil {
		t.Fatalf("newRelayRuntimeWithFactories() error: %v", err)
	}
	if runtime == nil {
		t.Fatal("runtime is nil")
	}
}

func TestNewRelayRuntime_ReturnsTransportErrors(t *testing.T) {
	cfg := testRelayConfig()
	cfg.TransportType = "mtls"
	cfg.QueueEnabled = false

	wantErr := errors.New("missing cert")
	_, err := newRelayRuntimeWithFactories(cfg, relayRuntimeFactories{
		newMTLSForwarder: func(caCert, clientCert, clientKey, homeAddr string) (forward.Forwarder, error) {
			return nil, wantErr
		},
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("error = %v, want wrapped %v", err, wantErr)
	}
}

func testRelayConfig() *config.Config {
	return &config.Config{
		ListenAddr:       "127.0.0.1:10025",
		TransportType:    "wireguard",
		HomeDeviceAddr:   "10.8.0.2:25",
		CACertPath:       "/certs/ca.pem",
		ClientCertPath:   "/certs/client.pem",
		ClientKeyPath:    "/certs/client-key.pem",
		MaxMessageBytes:  1024,
		ReadTimeout:      time.Second,
		WriteTimeout:     time.Second,
		QueueMaxRAMBytes: 200 * 1024 * 1024,
		QueueMaxMessages: 10000,
		QueueTTLHours:    168,
	}
}

type fakeForwarder struct {
	name   string
	closed bool
}

func (f *fakeForwarder) Forward(ctx context.Context, from string, to []string, data io.Reader) error {
	return nil
}

func (f *fakeForwarder) Close() error {
	f.closed = true
	return nil
}

type fakeRelayServer struct {
	listened bool
	shutdown bool
}

func (s *fakeRelayServer) ListenAndServe() error {
	s.listened = true
	return nil
}

func (s *fakeRelayServer) Shutdown(ctx context.Context) error {
	s.shutdown = true
	return nil
}

type fakeStrictMode struct {
	generateErr error
	applyErr    error
}

func (s *fakeStrictMode) GeneratePolicyMap() error {
	return s.generateErr
}

func (s *fakeStrictMode) ApplyToPostfix() error {
	return s.applyErr
}

type fakeNotifier struct {
	mu     sync.Mutex
	events []notify.Event
	closed bool
}

func (n *fakeNotifier) Send(ctx context.Context, event notify.Event) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.events = append(n.events, event)
	return nil
}

func (n *fakeNotifier) Close() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.closed = true
	return nil
}

func (n *fakeNotifier) Events() []notify.Event {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]notify.Event, len(n.events))
	copy(out, n.events)
	return out
}

func TestNewRelayRuntime_StartsEphemeralWatcherAndTLSMonitorAndCancelsOnClose(t *testing.T) {
	cfg := testRelayConfig()
	cfg.QueueEnabled = false
	cfg.WebhookURL = "https://webhook.example.test/alert"
	cfg.EphemeralCheckInterval = 15 * time.Second
	cfg.PostfixQueueDir = "/custom/spool/postfix"
	cfg.PostfixLogPath = "/custom/postfix-tls.log"

	notifier := &fakeNotifier{}
	var ephemeralCtx context.Context
	var gotInterval time.Duration
	var gotQueueDir string
	var gotAlertFunc func(ephemeral.VerifyResult)
	var tlsCtx context.Context
	var gotLogPath string

	runtime, err := newRelayRuntimeWithFactories(cfg, relayRuntimeFactories{
		newWebhookNotifier: func(url string) notify.Notifier {
			return notifier
		},
		newMultiNotifier: func(notifiers ...notify.Notifier) notify.Notifier {
			return notifier
		},
		newWireGuard: func(homeAddr string) forward.Forwarder {
			return &fakeForwarder{name: "wireguard"}
		},
		newSMTPServer: func(forwarder forward.Forwarder, cfg *config.Config) relayServer {
			return &fakeRelayServer{}
		},
		startEphemeralWatcher: func(ctx context.Context, interval time.Duration, queueDir string, alertFunc func(ephemeral.VerifyResult)) {
			ephemeralCtx = ctx
			gotInterval = interval
			gotQueueDir = queueDir
			gotAlertFunc = alertFunc
		},
		startTLSMonitor: func(ctx context.Context, logPath string, n notify.Notifier) {
			tlsCtx = ctx
			gotLogPath = logPath
		},
	})
	if err != nil {
		t.Fatalf("newRelayRuntimeWithFactories() error: %v", err)
	}

	if gotInterval != 15*time.Second {
		t.Fatalf("ephemeral interval = %s, want 15s", gotInterval)
	}
	if gotQueueDir != "/custom/spool/postfix" {
		t.Fatalf("ephemeral queueDir = %q, want %q", gotQueueDir, "/custom/spool/postfix")
	}
	if gotLogPath != "/custom/postfix-tls.log" {
		t.Fatalf("tls logPath = %q, want %q", gotLogPath, "/custom/postfix-tls.log")
	}

	gotAlertFunc(ephemeral.VerifyResult{
		Clean: false,
		Violations: []ephemeral.Violation{
			{Path: "/custom/spool/postfix/deferred/123"},
		},
	})
	events := notifier.Events()
	if len(events) != 1 || events[0].Type != "ephemeral_violation" {
		t.Fatalf("expected ephemeral_violation event, got %+v", events)
	}

	if err := runtime.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	if ephemeralCtx == nil || ephemeralCtx.Err() == nil {
		t.Fatal("ephemeral watcher context was not canceled on Close()")
	}
	if tlsCtx == nil || tlsCtx.Err() == nil {
		t.Fatal("TLS monitor context was not canceled on Close()")
	}
}

func TestRunTLSMonitor_TailsLogFileAndEmitsNotification(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "postfix-tls.log")
	notifier := &fakeNotifier{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		runTLSMonitor(ctx, logPath, notifier, 10*time.Millisecond)
	}()

	// Write log line after monitor has started (simulates Postfix starting after relay-daemon)
	time.Sleep(25 * time.Millisecond)
	line := "postfix/smtp[12345]: TLS is required, but was not offered by mail.example.com[1.2.3.4] for to=<alice@example.com>\n"
	if err := os.WriteFile(logPath, []byte(line), 0644); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(notifier.Events()) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	events := notifier.Events()
	if len(events) != 1 {
		t.Fatalf("expected 1 TLS event, got %d", len(events))
	}
	if events[0].Type != "tls_failure" {
		t.Errorf("event type = %q, want tls_failure", events[0].Type)
	}
	if strings.Contains(events[0].Details["log_line"], "alice@example.com") {
		t.Errorf("expected redacted email in log_line, got %q", events[0].Details["log_line"])
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runTLSMonitor did not exit after context cancellation")
	}
}
