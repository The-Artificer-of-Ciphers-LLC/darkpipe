// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package daemon assembles and manages the lifecycle of the cloud relay daemon.
package daemon

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"sync"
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
	Apply() error
}

// Daemon manages the assembled cloud relay runtime, background monitors, and shutdown lifecycle.
type Daemon struct {
	server           relayServer
	notifier         notify.Notifier
	pipeline         *forward.Pipeline
	shutdownCancel   context.CancelFunc
	ephemeralCancel  context.CancelFunc
	tlsMonitorCancel context.CancelFunc
	wg               sync.WaitGroup
}

type daemonDeps struct {
	dialer                forward.Dialer
	overflow              queue.ObjectStore
	notifier              notify.Notifier
	strictMode            strictMode
	newSMTPServer         func(forward.Forwarder, *config.Config, context.Context) relayServer
	startEphemeralWatcher func(context.Context, time.Duration, string, func(ephemeral.VerifyResult))
	startTLSMonitor       func(context.Context, string, notify.Notifier)
}

// Open assembles and starts the cloud relay daemon from the given configuration.
func Open(ctx context.Context, cfg *config.Config) (*Daemon, error) {
	return openWithDeps(ctx, cfg, daemonDeps{})
}

func openWithDeps(ctx context.Context, cfg *config.Config, deps daemonDeps) (*Daemon, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	daemonCtx, shutdownCancel := context.WithCancel(ctx)

	d := &Daemon{
		shutdownCancel: shutdownCancel,
	}
	deps = deps.withDefaults(cfg, &d.wg)

	notifier := deps.notifier
	if notifier == nil {
		notifier = buildNotifier(cfg)
	}
	d.notifier = notifier

	applyStrictMode(cfg, deps.strictMode)

	dialer := deps.dialer
	if dialer == nil {
		var err error
		dialer, err = buildDialer(cfg)
		if err != nil {
			shutdownCancel()
			if notifier != nil {
				_ = notifier.Close()
			}
			return nil, err
		}
	}

	msgQueue, err := buildQueue(daemonCtx, cfg, deps.overflow)
	if err != nil {
		shutdownCancel()
		if notifier != nil {
			_ = notifier.Close()
		}
		return nil, err
	}

	pipeline, err := forward.NewPipeline(forward.PipelineConfig{
		Dialer: dialer,
		Queue:  msgQueue,
	})
	if err != nil {
		shutdownCancel()
		if msgQueue != nil {
			_ = msgQueue.Close()
		}
		if notifier != nil {
			_ = notifier.Close()
		}
		return nil, fmt.Errorf("create delivery pipeline: %w", err)
	}
	d.pipeline = pipeline

	d.ephemeralCancel = startEphemeralWatcher(daemonCtx, cfg, deps, notifier)
	d.tlsMonitorCancel = startTLSMonitor(daemonCtx, cfg, deps, notifier)

	d.server = deps.newSMTPServer(pipeline, cfg, daemonCtx)
	log.Printf("Relay daemon listening on %s (forwarding to %s via %s)", cfg.ListenAddr, cfg.HomeDeviceAddr, cfg.TransportType)

	return d, nil
}

// ListenAndServe starts the SMTP server and blocks until shutdown.
func (d *Daemon) ListenAndServe() error {
	return d.server.ListenAndServe()
}

// Shutdown gracefully shuts down the SMTP server and cancels the daemon context.
func (d *Daemon) Shutdown(ctx context.Context) error {
	if d.shutdownCancel != nil {
		d.shutdownCancel()
	}
	return d.server.Shutdown(ctx)
}

// Close stops background watchers/monitors, waits for them to exit, and closes resources.
func (d *Daemon) Close() error {
	if d.shutdownCancel != nil {
		d.shutdownCancel()
		d.shutdownCancel = nil
	}
	if d.ephemeralCancel != nil {
		d.ephemeralCancel()
		d.ephemeralCancel = nil
	}
	if d.tlsMonitorCancel != nil {
		d.tlsMonitorCancel()
		d.tlsMonitorCancel = nil
	}

	d.wg.Wait()

	var firstErr error
	if d.notifier != nil {
		if err := d.notifier.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if d.pipeline != nil {
		if err := d.pipeline.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func buildNotifier(cfg *config.Config) notify.Notifier {
	if cfg.WebhookURL == "" {
		return nil
	}

	log.Printf("Enabling webhook notifications to %s", cfg.WebhookURL)
	return notify.NewWebhookNotifier(cfg.WebhookURL)
}

func startEphemeralWatcher(
	parentCtx context.Context,
	cfg *config.Config,
	deps daemonDeps,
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

	ctx, cancel := context.WithCancel(parentCtx)
	log.Printf("Starting ephemeral storage watcher (interval=%s, queue_dir=%s)", interval, queueDir)
	deps.startEphemeralWatcher(ctx, interval, queueDir, func(result ephemeral.VerifyResult) {
		if result.Err != nil {
			log.Printf("ALERT: Ephemeral storage verification failed in %s: %v", queueDir, result.Err)
			if notifier != nil {
				_ = notifier.Send(ctx, notify.Event{
					Type:      "ephemeral_violation",
					Domain:    "localhost",
					Message:   fmt.Sprintf("Ephemeral storage check failed: %v", result.Err),
					Timestamp: time.Now().UTC(),
					Details: map[string]string{
						"queue_dir": queueDir,
						"error":     result.Err.Error(),
					},
				})
			}
			return
		}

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
	parentCtx context.Context,
	cfg *config.Config,
	deps daemonDeps,
	notifier notify.Notifier,
) context.CancelFunc {
	logPath := cfg.PostfixLogPath
	if logPath == "" {
		logPath = "/tmp/postfix-tls.log"
	}

	ctx, cancel := context.WithCancel(parentCtx)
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
	fileInfo     os.FileInfo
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
			info, err := f.Stat()
			if err != nil {
				f.Close()
				select {
				case <-t.ctx.Done():
					return 0, io.EOF
				case <-time.After(t.pollInterval):
					continue
				}
			}
			t.file = f
			t.fileInfo = info
		}

		n, err := t.file.Read(p)
		if n > 0 {
			return n, nil
		}
		if err == io.EOF {
			if pathInfo, statErr := os.Stat(t.path); statErr == nil {
				if !os.SameFile(t.fileInfo, pathInfo) {
					t.file.Close()
					t.file = nil
					t.fileInfo = nil
					continue
				}
				if pos, seekErr := t.file.Seek(0, io.SeekCurrent); seekErr == nil && pathInfo.Size() < pos {
					if _, seekErr := t.file.Seek(0, io.SeekStart); seekErr == nil {
						continue
					}
				}
			}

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
		t.fileInfo = nil
		return err
	}
	return nil
}

func applyStrictMode(cfg *config.Config, mode strictMode) {
	if !cfg.StrictModeEnabled {
		return
	}

	log.Println("Applying strict TLS mode to Postfix...")
	if err := mode.Apply(); err != nil {
		log.Printf("WARNING: Failed to apply strict TLS mode to Postfix: %v", err)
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

func buildQueue(ctx context.Context, cfg *config.Config, overflow queue.ObjectStore) (*queue.MessageQueue, error) {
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
	msgQueue, err := queue.Open(ctx, queue.QueueConfig{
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

	log.Printf("Queue enabled: max_ram=%dMB max_messages=%d ttl=%dh",
		cfg.QueueMaxRAMBytes/(1024*1024), cfg.QueueMaxMessages, cfg.QueueTTLHours)
	return msgQueue, nil
}

func (d daemonDeps) withDefaults(cfg *config.Config, wg *sync.WaitGroup) daemonDeps {
	if d.strictMode == nil && cfg.StrictModeEnabled {
		d.strictMode = tls.NewStrictMode(true)
	}
	if d.newSMTPServer == nil {
		d.newSMTPServer = func(forwarder forward.Forwarder, cfg *config.Config, ctx context.Context) relayServer {
			return smtp.NewServer(forwarder, cfg, ctx)
		}
	}
	if d.startEphemeralWatcher == nil {
		d.startEphemeralWatcher = func(ctx context.Context, interval time.Duration, queueDir string, alertFunc func(ephemeral.VerifyResult)) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ephemeral.WatchAndVerify(ctx, interval, queueDir, alertFunc)
			}()
		}
	}
	if d.startTLSMonitor == nil {
		d.startTLSMonitor = func(ctx context.Context, logPath string, notifier notify.Notifier) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				runTLSMonitor(ctx, logPath, notifier, 250*time.Millisecond)
			}()
		}
	}
	return d
}
