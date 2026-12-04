// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/darkpipe/darkpipe/cloud-relay/relay/config"
	"github.com/darkpipe/darkpipe/cloud-relay/relay/ephemeral"
	"github.com/darkpipe/darkpipe/cloud-relay/relay/forward"
	"github.com/darkpipe/darkpipe/cloud-relay/relay/notify"
	"github.com/darkpipe/darkpipe/cloud-relay/relay/queue"
	"github.com/darkpipe/darkpipe/cloud-relay/relay/smtp"
	"github.com/darkpipe/darkpipe/cloud-relay/relay/tls"
)

type relayServer interface {
	ListenAndServe() error
	Shutdown(context.Context) error
}

type strictMode interface {
	GeneratePolicyMap() error
	ApplyToPostfix() error
}

type relayRuntime struct {
	server           relayServer
	notifier         notify.Notifier
	pipeline         *forward.Pipeline
	ephemeralCancel  context.CancelFunc
	tlsMonitorCancel context.CancelFunc
}

type runtimeDeps struct {
	dialer                forward.Dialer
	overflow              queue.ObjectStore
	notifier              notify.Notifier
	strictMode            strictMode
	newSMTPServer         func(forward.Forwarder, *config.Config) relayServer
	startEphemeralWatcher func(context.Context, time.Duration, string, func(ephemeral.VerifyResult))
	startTLSMonitor       func(context.Context, string, notify.Notifier)
}

func newRelayRuntime(cfg *config.Config) (*relayRuntime, error) {
	return newRelayRuntimeWithDeps(cfg, runtimeDeps{})
}

func newRelayRuntimeWithDeps(cfg *config.Config, deps runtimeDeps) (*relayRuntime, error) {
	deps = deps.withDefaults(cfg)

	notifier := deps.notifier
	if notifier == nil {
		notifier = buildNotifier(cfg)
	}
	applyStrictMode(cfg, deps.strictMode)

	dialer := deps.dialer
	if dialer == nil {
		var err error
		dialer, err = buildDialer(cfg)
		if err != nil {
			_ = notifier.Close()
			return nil, err
		}
	}

	msgQueue, err := buildQueue(cfg, deps.overflow)
	if err != nil {
		_ = notifier.Close()
		return nil, err
	}

	pipeline, err := forward.NewPipeline(forward.PipelineConfig{
		Dialer: dialer,
		Queue:  msgQueue,
	})
	if err != nil {
		if msgQueue != nil {
			_ = msgQueue.Close()
		}
		_ = notifier.Close()
		return nil, fmt.Errorf("create delivery pipeline: %w", err)
	}

	ephemeralCancel := startEphemeralWatcher(cfg, deps, notifier)
	tlsMonitorCancel := startTLSMonitor(cfg, deps, notifier)

	server := deps.newSMTPServer(pipeline, cfg)
	log.Printf("Relay daemon listening on %s (forwarding to %s via %s)", cfg.ListenAddr, cfg.HomeDeviceAddr, cfg.TransportType)

	return &relayRuntime{
		server:           server,
		notifier:         notifier,
		pipeline:         pipeline,
		ephemeralCancel:  ephemeralCancel,
		tlsMonitorCancel: tlsMonitorCancel,
	}, nil
}

func (r *relayRuntime) ListenAndServe() error {
	return r.server.ListenAndServe()
}

func (r *relayRuntime) Shutdown(ctx context.Context) error {
	return r.server.Shutdown(ctx)
}

func (r *relayRuntime) Close() error {
	if r.ephemeralCancel != nil {
		r.ephemeralCancel()
		r.ephemeralCancel = nil
	}
	if r.tlsMonitorCancel != nil {
		r.tlsMonitorCancel()
		r.tlsMonitorCancel = nil
	}
	var firstErr error
	if r.notifier != nil {
		if err := r.notifier.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if r.pipeline != nil {
		if err := r.pipeline.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func buildNotifier(cfg *config.Config) notify.Notifier {
	if cfg.WebhookURL == "" {
		return &noopNotifier{}
	}

	log.Printf("Enabling webhook notifications to %s", cfg.WebhookURL)
	return notify.NewMultiNotifier(notify.NewWebhookNotifier(cfg.WebhookURL))
}

func startEphemeralWatcher(
	cfg *config.Config,
	deps runtimeDeps,
	notifier notify.Notifier,
) context.CancelFunc {
	interval := cfg.EphemeralCheckInterval
	if interval <= 0 {
		interval = 60 * time.Second
	}
	queueDir := cfg.PostfixQueueDir
	if queueDir == "" {
		queueDir = "/var/spool/postfix"
	}

	ctx, cancel := context.WithCancel(context.Background())
	log.Printf("Starting ephemeral storage watcher (interval=%s, queue_dir=%s)", interval, queueDir)
	deps.startEphemeralWatcher(ctx, interval, queueDir, func(result ephemeral.VerifyResult) {
		log.Printf("ALERT: Ephemeral storage verification failed: %d violation(s) in %s", len(result.Violations), queueDir)
		if notifier != nil {
			_ = notifier.Send(ctx, notify.Event{
				Type:      "ephemeral_violation",
				Domain:    "localhost",
				Message:   fmt.Sprintf("Ephemeral storage check found %d persisted mail file(s)", len(result.Violations)),
				Timestamp: time.Now().UTC(),
				Details: map[string]string{
					"queue_dir":       queueDir,
					"violation_count": fmt.Sprintf("%d", len(result.Violations)),
				},
			})
		}
	})
	return cancel
}

func startTLSMonitor(
	cfg *config.Config,
	deps runtimeDeps,
	notifier notify.Notifier,
) context.CancelFunc {
	logPath := cfg.PostfixLogPath
	if logPath == "" {
		logPath = "/tmp/postfix-tls.log"
	}

	ctx, cancel := context.WithCancel(context.Background())
	log.Printf("Starting TLS monitor (log_path=%s)", logPath)
	deps.startTLSMonitor(ctx, logPath, notifier)
	return cancel
}

func runTLSMonitor(ctx context.Context, logPath string, notifier notify.Notifier, pollInterval time.Duration) {
	reader := newTailFileReader(ctx, logPath, pollInterval)
	defer reader.Close()

	monitor := tls.NewTLSMonitor(reader, notifier)
	if err := monitor.Monitor(ctx); err != nil {
		log.Printf("TLS monitor stopped with error: %v", err)
	}
}

type tailFileReader struct {
	ctx          context.Context
	path         string
	pollInterval time.Duration
	file         *os.File
}

func newTailFileReader(ctx context.Context, path string, pollInterval time.Duration) *tailFileReader {
	if pollInterval <= 0 {
		pollInterval = 250 * time.Millisecond
	}
	return &tailFileReader{
		ctx:          ctx,
		path:         path,
		pollInterval: pollInterval,
	}
}

func (t *tailFileReader) Read(p []byte) (int, error) {
	for {
		if t.ctx.Err() != nil {
			return 0, io.EOF
		}

		if t.file == nil {
			f, err := os.Open(t.path)
			if err != nil {
				select {
				case <-t.ctx.Done():
					return 0, io.EOF
				case <-time.After(t.pollInterval):
					continue
				}
			}
			t.file = f
		}

		n, err := t.file.Read(p)
		if n > 0 {
			return n, nil
		}
		if err == io.EOF {
			select {
			case <-t.ctx.Done():
				return 0, io.EOF
			case <-time.After(t.pollInterval):
				continue
			}
		}
		if err != nil {
			return 0, err
		}
	}
}

func (t *tailFileReader) Close() error {
	if t.file != nil {
		err := t.file.Close()
		t.file = nil
		return err
	}
	return nil
}

func applyStrictMode(cfg *config.Config, mode strictMode) {
	if !cfg.StrictModeEnabled {
		return
	}

	log.Println("Applying strict TLS mode to Postfix...")
	if err := mode.GeneratePolicyMap(); err != nil {
		log.Printf("WARNING: Failed to generate TLS policy map: %v", err)
	}
	if err := mode.ApplyToPostfix(); err != nil {
		log.Printf("WARNING: Failed to apply strict mode to Postfix: %v", err)
	}
}

func buildDialer(cfg *config.Config) (forward.Dialer, error) {
	if cfg.TransportType == "mtls" {
		log.Println("Initializing mTLS dialer...")
		dialer, err := forward.NewMTLSDialer(
			cfg.CACertPath,
			cfg.ClientCertPath,
			cfg.ClientKeyPath,
			cfg.HomeDeviceAddr,
		)
		if err != nil {
			return nil, fmt.Errorf("create mTLS dialer: %w", err)
		}
		return dialer, nil
	}

	log.Println("Initializing WireGuard dialer...")
	return forward.NewWireGuardDialer(cfg.HomeDeviceAddr), nil
}

func buildQueue(cfg *config.Config, overflow queue.ObjectStore) (*queue.MessageQueue, error) {
	if !cfg.QueueEnabled {
		log.Println("Queue disabled: mail will bounce when home device is offline")
		return nil, nil
	}

	if cfg.OverflowEnabled && overflow == nil {
		log.Printf("Initializing S3 overflow storage: endpoint=%s bucket=%s", cfg.OverflowEndpoint, cfg.OverflowBucket)
		s3Overflow, err := queue.NewOverflowStorage(
			cfg.OverflowEndpoint,
			cfg.OverflowAccessKey,
			cfg.OverflowSecretKey,
			cfg.OverflowBucket,
			cfg.OverflowUseSSL,
		)
		if err != nil {
			return nil, fmt.Errorf("initialize overflow storage: %w", err)
		}
		overflow = s3Overflow
		log.Println("S3 overflow storage enabled")
	}

	log.Println("Initializing encrypted message queue...")
	msgQueue, err := queue.NewMessageQueue(queue.QueueConfig{
		KeyPath:      cfg.QueueKeyPath,
		MaxRAMBytes:  cfg.QueueMaxRAMBytes,
		MaxMessages:  cfg.QueueMaxMessages,
		TTLHours:     cfg.QueueTTLHours,
		SnapshotPath: cfg.QueueSnapshotPath,
		Overflow:     overflow,
	})
	if err != nil {
		return nil, fmt.Errorf("initialize message queue: %w", err)
	}

	if cfg.QueueSnapshotPath != "" {
		if _, err := os.Stat(cfg.QueueSnapshotPath); err == nil {
			if err := msgQueue.Restore(); err != nil {
				log.Printf("WARNING: Failed to restore queue snapshot %s: %v", cfg.QueueSnapshotPath, err)
			}
		}
	}

	log.Printf("Queue enabled: max_ram=%dMB max_messages=%d ttl=%dh",
		cfg.QueueMaxRAMBytes/(1024*1024), cfg.QueueMaxMessages, cfg.QueueTTLHours)
	return msgQueue, nil
}

func (d runtimeDeps) withDefaults(cfg *config.Config) runtimeDeps {
	if d.strictMode == nil && cfg.StrictModeEnabled {
		d.strictMode = tls.NewStrictMode(true)
	}
	if d.newSMTPServer == nil {
		d.newSMTPServer = func(forwarder forward.Forwarder, cfg *config.Config) relayServer {
			return smtp.NewServer(forwarder, cfg)
		}
	}
	if d.startEphemeralWatcher == nil {
		d.startEphemeralWatcher = func(ctx context.Context, interval time.Duration, queueDir string, alertFunc func(ephemeral.VerifyResult)) {
			go ephemeral.WatchAndVerify(ctx, interval, queueDir, alertFunc)
		}
	}
	if d.startTLSMonitor == nil {
		d.startTLSMonitor = func(ctx context.Context, logPath string, notifier notify.Notifier) {
			go runTLSMonitor(ctx, logPath, notifier, 250*time.Millisecond)
		}
	}
	return d
}

// noopNotifier is a no-op notifier used when webhook notifications are disabled.
type noopNotifier struct{}

func (n *noopNotifier) Send(ctx context.Context, event notify.Event) error {
	return nil
}

func (n *noopNotifier) Close() error {
	return nil
}
