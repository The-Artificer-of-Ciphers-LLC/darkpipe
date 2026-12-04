// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/darkpipe/darkpipe/monitoring/cert"
	"github.com/darkpipe/darkpipe/monitoring/status"
	"github.com/darkpipe/darkpipe/profiles/pkg/profileserver"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "qr":
			RunQRCommand(os.Args[2:])
			return
		case "status":
			status.RunStatusCommand(os.Args[2:])
			return
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := profileserver.LoadConfigFromEnv()

	if len(cfg.MonitorCertPaths) > 0 {
		rotationDays := getEnvInt("CERT_ROTATION_DAYS", cert.DefaultRotationDays)
		watcher, err := cert.NewCertWatcherWithRotation(cfg.MonitorCertPaths, rotationDays)
		if err != nil {
			log.Printf("WARNING: Invalid CERT_ROTATION_DAYS (%v), using default %d", err, cert.DefaultRotationDays)
			watcher, _ = cert.NewCertWatcherWithRotation(cfg.MonitorCertPaths, cert.DefaultRotationDays)
			rotationDays = cert.DefaultRotationDays
		}
		mgr := cert.NewLifecycleManager(
			watcher,
			cert.RetryRenewer{},
			cert.NewServiceReloader(cert.DefaultServices()),
		)
		renewalType := cert.RenewalType(getEnv("CERT_RENEWAL_TYPE", string(cert.LetsEncrypt)))
		go cert.StartLifecycleLoop(ctx, mgr, cfg.MonitorCertPaths, func(path string) cert.RotatorConfig {
			return cert.RotatorConfig{
				CertName:     cfg.Hostname,
				RenewalType:  renewalType,
				CertPath:     path,
				RotationDays: rotationDays,
			}
		}, 12*time.Hour)
	}

	srv, err := profileserver.New(cfg)
	if err != nil {
		log.Fatalf("Profile server error: %v", err)
	}
	if err := srv.Run(ctx); err != nil {
		log.Fatalf("Profile server error: %v", err)
	}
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
