// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"log"
	"os"
	"time"

	"github.com/darkpipe/darkpipe/monitoring/cert"
	"github.com/darkpipe/darkpipe/monitoring/status"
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

	if certPaths := splitEnvList(os.Getenv("MONITOR_CERT_PATHS")); len(certPaths) > 0 {
		rotationDays := getEnvInt("CERT_ROTATION_DAYS", cert.DefaultRotationDays)
		watcher, err := cert.NewCertWatcherWithRotation(certPaths, rotationDays)
		if err != nil {
			log.Printf("WARNING: Invalid CERT_ROTATION_DAYS (%v), using default %d", err, cert.DefaultRotationDays)
			watcher, _ = cert.NewCertWatcherWithRotation(certPaths, cert.DefaultRotationDays)
			rotationDays = cert.DefaultRotationDays
		}
		mgr := cert.NewLifecycleManager(
			watcher,
			cert.RetryRenewer{},
			cert.NewServiceReloader(cert.DefaultServices()),
		)
		renewalType := cert.RenewalType(getEnv("CERT_RENEWAL_TYPE", string(cert.LetsEncrypt)))
		certName := getEnv("MAIL_HOSTNAME", "mail.example.com")
		lifecycleCtx, lifecycleCancel := context.WithCancel(context.Background())
		defer lifecycleCancel()
		go cert.StartLifecycleLoop(lifecycleCtx, mgr, certPaths, func(path string) cert.RotatorConfig {
			return cert.RotatorConfig{
				CertName:     certName,
				RenewalType:  renewalType,
				CertPath:     path,
				RotationDays: rotationDays,
			}
		}, 12*time.Hour)
	}

	if err := runProfileRuntime(); err != nil {
		log.Fatalf("Profile server error: %v", err)
	}
}
