// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package health provides typed, context-aware transport health checks for
// WireGuard and post-quantum mTLS links.
package health

import (
	"context"
	"crypto/tls"
	"fmt"
	"time"

	"github.com/darkpipe/darkpipe/transport/mtls"
	"github.com/darkpipe/darkpipe/transport/pki/ca"
	"github.com/darkpipe/darkpipe/transport/wireguard/monitor"
)

// TransportType identifies which transport is being health-checked.
type TransportType string

const (
	// WireGuard transport using kernel/userspace WireGuard tunnel.
	WireGuard TransportType = "wireguard"
	// MTLS transport using mutual TLS over persistent TCP connection.
	MTLS TransportType = "mtls"
)

// HealthStatus holds the result of a single health check.
type HealthStatus struct {
	Transport TransportType
	Healthy   bool
	LastCheck time.Time
	Error     string
	Details   map[string]string
}

// WireGuardConfig holds the parameters for checking WireGuard health.
type WireGuardConfig struct {
	DeviceName      string        // e.g. "wg0"
	MaxHandshakeAge time.Duration // Default: 5 minutes
}

// MTLSConfig holds the parameters for checking mTLS health.
type MTLSConfig struct {
	ServerAddr string // host:port of the mTLS server
	CACertPath string // PEM CA cert for server verification
	CertPath   string // Client cert PEM path
	KeyPath    string // Client key PEM path
}

// CheckWireGuard performs a context-aware health check for a WireGuard device.
func CheckWireGuard(ctx context.Context, cfg WireGuardConfig) HealthStatus {
	now := time.Now()
	status := HealthStatus{
		Transport: WireGuard,
		LastCheck: now,
		Details:   make(map[string]string),
	}

	deviceName := cfg.DeviceName
	if deviceName == "" {
		deviceName = "wg0"
	}
	maxHandshakeAge := cfg.MaxHandshakeAge
	if maxHandshakeAge <= 0 {
		maxHandshakeAge = monitor.DefaultMaxHandshakeAge
	}

	status.Details["device"] = deviceName
	status.Details["max_handshake_age"] = maxHandshakeAge.String()

	if err := ctx.Err(); err != nil {
		status.Error = fmt.Sprintf("context cancelled: %v", err)
		return status
	}

	th := monitor.GetTunnelHealth(deviceName, maxHandshakeAge)
	status.Healthy = th.Healthy
	status.Error = th.Error

	status.Details["peer_count"] = fmt.Sprintf("%d", len(th.Peers))
	for i, peer := range th.Peers {
		prefix := fmt.Sprintf("peer_%d", i)
		status.Details[prefix+"_pubkey"] = shortPubKey(peer.PublicKey)
		status.Details[prefix+"_healthy"] = fmt.Sprintf("%t", peer.Healthy)
		if peer.HandshakeAge > 0 {
			status.Details[prefix+"_handshake_age"] = peer.HandshakeAge.Round(time.Second).String()
		}
	}

	return status
}

// CheckMTLS performs a context-aware health check for a post-quantum mTLS
// endpoint, validating local certificate expiry and dialing the server with
// the shared ADR-0007 TLS 1.3 policy.
func CheckMTLS(ctx context.Context, cfg MTLSConfig) HealthStatus {
	now := time.Now()
	status := HealthStatus{
		Transport: MTLS,
		LastCheck: now,
		Details:   make(map[string]string),
	}

	if cfg.ServerAddr == "" {
		status.Error = "server address is required"
		return status
	}

	status.Details["server"] = cfg.ServerAddr

	// Check local certificate validity first (no network needed).
	if cfg.CertPath != "" {
		certExpiry, err := ca.CheckCertExpiry(cfg.CertPath)
		if err != nil {
			status.Error = fmt.Sprintf("check client cert: %v", err)
			return status
		}
		status.Details["cert_expiry"] = certExpiry.Format(time.RFC3339)
		status.Details["cert_remaining"] = time.Until(certExpiry).Round(time.Minute).String()

		if time.Until(certExpiry) <= 0 {
			status.Error = "client certificate has expired"
			return status
		}
	}

	tlsConfig, err := buildMTLSProbeConfig(cfg)
	if err != nil {
		status.Error = fmt.Sprintf("build TLS config: %v", err)
		return status
	}

	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	dialer := &tls.Dialer{Config: tlsConfig}
	start := time.Now()
	conn, err := dialer.DialContext(dialCtx, "tcp", cfg.ServerAddr)
	if err != nil {
		status.Error = fmt.Sprintf("TLS handshake failed: %v", err)
		return status
	}
	defer conn.Close()

	tlsConn, ok := conn.(*tls.Conn)
	if !ok {
		status.Error = "unexpected connection type from tls.Dialer"
		return status
	}

	latency := time.Since(start)
	status.Details["connection_latency"] = latency.Round(time.Millisecond).String()

	info := mtls.InspectConnectionState(tlsConn.ConnectionState())
	if info.HasPeerCert {
		status.Details["server_cert_cn"] = info.PeerCertCN
		status.Details["server_cert_expiry"] = info.PeerCertExpiry.Format(time.RFC3339)
		status.Details["server_cert_sig_alg"] = info.PeerCertSigAlg
		status.Details["post_quantum_auth"] = fmt.Sprintf("%t", info.PostQuantumAuth)
	}
	status.Details["tls_version"] = info.TLSVersion
	status.Details["tls_curve"] = info.Curve
	status.Details["post_quantum"] = fmt.Sprintf("%t", info.PostQuantum)
	status.Details["negotiated_protocol"] = info.NegotiatedProtocol

	status.Healthy = true
	return status
}

func buildMTLSProbeConfig(cfg MTLSConfig) (*tls.Config, error) {
	tlsConfig := mtls.NewBaseTLSConfig()

	if cfg.CACertPath != "" {
		rootCAs, err := mtls.LoadCAPool(cfg.CACertPath)
		if err != nil {
			return nil, err
		}
		tlsConfig.RootCAs = rootCAs
	}

	if cfg.CertPath != "" && cfg.KeyPath != "" {
		cert, err := tls.LoadX509KeyPair(cfg.CertPath, cfg.KeyPath)
		if err != nil {
			return nil, fmt.Errorf("load client cert/key: %w", err)
		}
		tlsConfig.Certificates = []tls.Certificate{cert}
	}

	return tlsConfig, nil
}

func shortPubKey(key string) string {
	if len(key) <= 16 {
		return key
	}
	return key[:16] + "..."
}
