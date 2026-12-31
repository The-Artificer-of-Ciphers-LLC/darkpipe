// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package health

import (
	"context"
	"strings"
	"testing"
	"time"

	thealth "github.com/darkpipe/darkpipe/transport/health"
)

func TestCheckTunnel_UnknownTransportType(t *testing.T) {
	t.Parallel()

	res := CheckTunnel(context.Background(), TunnelConfig{
		TransportType: "carrier-pigeon",
	})

	if res.Name != "tunnel" {
		t.Errorf("Name = %q, want %q", res.Name, "tunnel")
	}
	if res.Status != "error" {
		t.Errorf("Status = %q, want %q", res.Status, "error")
	}
	if !strings.Contains(res.Message, "unknown transport type") {
		t.Errorf("Message = %q, want mention of unknown transport type", res.Message)
	}
}

func TestCheckTunnel_WireGuardCancelledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	res := CheckTunnel(ctx, TunnelConfig{
		TransportType: "wireguard",
		WireGuard: thealth.WireGuardConfig{
			DeviceName:      "wg0",
			MaxHandshakeAge: 3 * time.Minute,
		},
	})

	if res.Name != "tunnel" {
		t.Errorf("Name = %q, want %q", res.Name, "tunnel")
	}
	if res.Status != "error" {
		t.Errorf("Status = %q, want %q", res.Status, "error")
	}
	if !strings.Contains(res.Message, "context cancelled") {
		t.Errorf("Message = %q, want context cancelled error", res.Message)
	}
}

func TestCheckTunnel_MTLSMissingServerAddr(t *testing.T) {
	t.Parallel()

	checker := NewTunnelChecker(TunnelConfig{
		TransportType: "mtls",
		MTLS:          thealth.MTLSConfig{},
	})
	res := checker(context.Background())

	if res.Name != "tunnel" {
		t.Errorf("Name = %q, want %q", res.Name, "tunnel")
	}
	if res.Status != "error" {
		t.Errorf("Status = %q, want %q", res.Status, "error")
	}
	if !strings.Contains(res.Message, "server address is required") {
		t.Errorf("Message = %q, want server address error", res.Message)
	}
}
