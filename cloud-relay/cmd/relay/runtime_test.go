// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"net"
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
	"github.com/darkpipe/darkpipe/transport/mtls/testutil"
)

func TestNewRelayRuntime_WireGuardWithoutQueue(t *testing.T) {
	cfg := testRelayConfig()
	cfg.TransportType = "wireguard"
	cfg.QueueEnabled = false

	server := &fakeRelayServer{}
	var serverForwarder forward.Forwarder

	runtime, err := newRelayRuntimeWithDeps(cfg, runtimeDeps{
		newSMTPServer: func(forwarder forward.Forwarder, cfg *config.Config) relayServer {
			serverForwarder = forwarder
			return server
		},
	})
	if err != nil {
		t.Fatalf("newRelayRuntimeWithDeps() error: %v", err)
	}

	if serverForwarder == nil || serverForwarder != runtime.pipeline {
		t.Fatal("server did not receive the assembled Pipeline")
	}
	if runtime.pipeline.Queue() != nil {
		t.Fatal("expected nil queue when QueueEnabled is false")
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
}

func TestNewRelayRuntime_MTLSQueueAndOverflowAssembly(t *testing.T) {
	tmpDir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, tmpDir)

	cfg := testRelayConfig()
	cfg.TransportType = "mtls"
	cfg.CACertPath = certs.CACert
	cfg.ClientCertPath = certs.ClientCert
	cfg.ClientKeyPath = certs.ClientKey
	cfg.QueueEnabled = true
	cfg.QueueKeyPath = filepath.Join(tmpDir, "queue", "identity")
	cfg.QueueMaxRAMBytes = 64 * 1024 * 1024
	cfg.QueueMaxMessages = 42
	cfg.QueueTTLHours = 12
	cfg.QueueSnapshotPath = filepath.Join(tmpDir, "queue", "snapshot.json")
	cfg.OverflowEnabled = true

	server := &fakeRelayServer{}
	overflow := &stubObjectStore{}
	var serverForwarder forward.Forwarder

	runtime, err := newRelayRuntimeWithDeps(cfg, runtimeDeps{
		overflow: overflow,
		newSMTPServer: func(forwarder forward.Forwarder, cfg *config.Config) relayServer {
			serverForwarder = forwarder
			return server
		},
	})
	if err != nil {
		t.Fatalf("newRelayRuntimeWithDeps() error: %v", err)
	}

	if serverForwarder != runtime.pipeline {
		t.Fatal("server did not receive assembled Pipeline")
	}
	if runtime.pipeline.Queue() == nil {
		t.Fatal("expected non-nil MessageQueue on Pipeline")
	}

	if err := runtime.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown() error: %v", err)
	}
	if !server.shutdown {
		t.Fatal("server was not shut down")
	}
	if err := runtime.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	if _, err := os.Stat(cfg.QueueSnapshotPath); err != nil {
		t.Fatalf("expected snapshot written on Close(): %v", err)
	}
}

func TestNewRelayRuntime_ClosesQueueAndRestoresSnapshot(t *testing.T) {
	tempDir := t.TempDir()
	snapshotPath := filepath.Join(tempDir, "queue-state", "snapshot.json")
	keyPath := filepath.Join(tempDir, "queue-state", "identity")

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

	runtime, err := newRelayRuntimeWithDeps(cfg, runtimeDeps{
		dialer: stubDialer{fn: func(context.Context) (net.Conn, error) {
			return nil, errors.New("offline")
		}},
		newSMTPServer: func(forwarder forward.Forwarder, cfg *config.Config) relayServer {
			return &fakeRelayServer{}
		},
	})
	if err != nil {
		t.Fatalf("newRelayRuntimeWithDeps() error: %v", err)
	}

	assembledQueue := runtime.pipeline.Queue()
	if assembledQueue == nil {
		t.Fatal("assembledQueue is nil")
	}
	if assembledQueue.Len() != 1 {
		t.Fatalf("assembledQueue.Len() = %d, want 1 restored message", assembledQueue.Len())
	}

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

func TestNewRelayRuntime_RestoresWithoutSnapshotWhenOverflowEnabled(t *testing.T) {
	tempDir := t.TempDir()
	keyPath := filepath.Join(tempDir, "queue-state", "identity")
	snapshotPath := filepath.Join(tempDir, "queue-state", "snapshot.json") // does not exist

	overflow := &stubObjectStore{
		objects: map[string][]byte{
			"darkpipe/queue/corrupt": []byte("DPQ1\x00\x00\x00\x04bad!"),
		},
	}

	cfg := testRelayConfig()
	cfg.TransportType = "wireguard"
	cfg.QueueEnabled = true
	cfg.QueueKeyPath = keyPath
	cfg.QueueSnapshotPath = snapshotPath
	cfg.OverflowEnabled = true

	runtime, err := newRelayRuntimeWithDeps(cfg, runtimeDeps{
		overflow: overflow,
		dialer: stubDialer{fn: func(context.Context) (net.Conn, error) {
			return nil, errors.New("offline")
		}},
		newSMTPServer: func(forwarder forward.Forwarder, cfg *config.Config) relayServer {
			return &fakeRelayServer{}
		},
	})
	if err != nil {
		t.Fatalf("newRelayRuntimeWithDeps() error: %v", err)
	}
	defer runtime.Close()

	// Startup should have scanned overflow even without snapshot.json and cleaned up the corrupted object
	if len(overflow.deleted) != 1 || overflow.deleted[0] != "darkpipe/queue/corrupt" {
		t.Errorf("expected startup RestoreContext to scan S3 and delete corrupted orphan, deleted=%v", overflow.deleted)
	}
}

func TestNewRelayRuntime_StrictModeWarningsDoNotFailAssembly(t *testing.T) {
	cfg := testRelayConfig()
	cfg.StrictModeEnabled = true
	cfg.QueueEnabled = false

	runtime, err := newRelayRuntimeWithDeps(cfg, runtimeDeps{
		strictMode: &fakeStrictMode{
			generateErr: errors.New("generate failed"),
			applyErr:    errors.New("apply failed"),
		},
		newSMTPServer: func(forwarder forward.Forwarder, cfg *config.Config) relayServer {
			return &fakeRelayServer{}
		},
	})
	if err != nil {
		t.Fatalf("newRelayRuntimeWithDeps() error: %v", err)
	}
	defer runtime.Close()
}

func TestNewRelayRuntime_ReturnsTransportErrors(t *testing.T) {
	cfg := testRelayConfig()
	cfg.TransportType = "mtls"
	cfg.CACertPath = "/nonexistent/ca.pem"
	cfg.QueueEnabled = false

	if _, err := newRelayRuntimeWithDeps(cfg, runtimeDeps{}); err == nil {
		t.Fatal("expected error for missing mTLS cert, got nil")
	}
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

	runtime, err := newRelayRuntimeWithDeps(cfg, runtimeDeps{
		notifier: notifier,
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
		t.Fatalf("newRelayRuntimeWithDeps() error: %v", err)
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
		QueueMaxRAMBytes: 64 * 1024 * 1024,
		QueueMaxMessages: 10000,
		QueueTTLHours:    168,
	}
}

type stubDialer struct {
	fn func(ctx context.Context) (net.Conn, error)
}

func (d stubDialer) DialContext(ctx context.Context) (net.Conn, error) {
	return d.fn(ctx)
}

type stubObjectStore struct {
	mu      sync.Mutex
	objects map[string][]byte
	deleted []string
}

func (s *stubObjectStore) Upload(_ context.Context, key string, data []byte) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.objects == nil {
		s.objects = make(map[string][]byte)
	}
	s.objects[key] = append([]byte(nil), data...)
	return key, nil
}

func (s *stubObjectStore) Download(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if data, ok := s.objects[key]; ok {
		return append([]byte(nil), data...), nil
	}
	return nil, os.ErrNotExist
}

func (s *stubObjectStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, key)
	s.deleted = append(s.deleted, key)
	return nil
}

func (s *stubObjectStore) List(_ context.Context, prefix string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keys []string
	for k := range s.objects {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	return keys, nil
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
