// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/darkpipe/darkpipe/monitoring/runtime"
	"github.com/darkpipe/darkpipe/profiles/pkg/profileserver"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "qr":
			RunQRCommand(os.Args[2:])
			return
		case "status":
			runtime.RunStatusCommand(os.Args[2:])
			return
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := profileserver.LoadConfigFromEnv()
	srv, err := profileserver.New(cfg)
	if err != nil {
		log.Fatalf("Profile server error: %v", err)
	}
	if err := srv.Run(ctx); err != nil {
		log.Fatalf("Profile server error: %v", err)
	}
}
