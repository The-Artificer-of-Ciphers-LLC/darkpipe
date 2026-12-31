// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package health

import (
	"context"
	"fmt"
	"time"

	thealth "github.com/darkpipe/darkpipe/transport/health"
)

// TunnelConfig configures transport tunnel health checks explicitly without reading environment variables.
type TunnelConfig struct {
	TransportType string
	WireGuard     thealth.WireGuardConfig
	MTLS          thealth.MTLSConfig
}

// NewTunnelChecker returns a CheckFunc that checks the configured transport tunnel.
func NewTunnelChecker(cfg TunnelConfig) CheckFunc {
	return func(ctx context.Context) CheckResult {
		return CheckTunnel(ctx, cfg)
	}
}

// CheckTunnel performs a health check on the configured transport tunnel
// (WireGuard or mTLS) by leveraging the transport/health package.
func CheckTunnel(ctx context.Context, cfg TunnelConfig) CheckResult {
	result := CheckResult{
		Name:   "tunnel",
		Status: "ok",
	}

	transportType := cfg.TransportType
	if transportType == "" {
		transportType = "wireguard"
	}

	var status thealth.HealthStatus

	switch transportType {
	case "wireguard":
		wgCfg := cfg.WireGuard
		if wgCfg.DeviceName == "" {
			wgCfg.DeviceName = "wg0"
		}
		if wgCfg.MaxHandshakeAge <= 0 {
			wgCfg.MaxHandshakeAge = 5 * time.Minute
		}
		status = thealth.CheckWireGuard(ctx, wgCfg)

	case "mtls":
		status = thealth.CheckMTLS(ctx, cfg.MTLS)

	default:
		result.Status = "error"
		result.Message = fmt.Sprintf("unknown transport type: %s", transportType)
		return result
	}

	if !status.Healthy {
		result.Status = "error"
		result.Message = status.Error
	} else {
		result.Message = fmt.Sprintf("%s tunnel healthy", transportType)
	}

	return result
}
