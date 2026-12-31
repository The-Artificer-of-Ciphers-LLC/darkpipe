// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package health

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"testing"

	"github.com/darkpipe/darkpipe/transport/mtls/testutil"
)

func TestCheckWireGuard_ReturnsCorrectTransportType(t *testing.T) {
	cfg := WireGuardConfig{DeviceName: "wg-nonexistent"}
	status := CheckWireGuard(context.Background(), cfg)

	if status.Transport != WireGuard {
		t.Fatalf("expected transport %q, got %q", WireGuard, status.Transport)
	}
}

func TestCheckWireGuard_UnhealthyIncludesError(t *testing.T) {
	cfg := WireGuardConfig{DeviceName: "wg-nonexistent"}
	status := CheckWireGuard(context.Background(), cfg)

	if status.Healthy {
		t.Fatal("expected unhealthy status for non-existent device")
	}
	if status.Error == "" {
		t.Fatal("expected error message for non-existent device")
	}
	t.Logf("WireGuard error (expected): %s", status.Error)
}

func TestCheckWireGuard_DefaultsWithoutMutation(t *testing.T) {
	cfg := WireGuardConfig{}
	status := CheckWireGuard(context.Background(), cfg)

	if status.Details == nil {
		t.Fatal("expected Details map to be non-nil")
	}
	if status.Details["device"] != "wg0" {
		t.Fatalf("expected default device=wg0, got %q", status.Details["device"])
	}
	if status.Details["max_handshake_age"] == "" {
		t.Fatal("expected max_handshake_age to be populated")
	}
	if cfg.DeviceName != "" || cfg.MaxHandshakeAge != 0 {
		t.Fatal("CheckWireGuard mutated caller config")
	}
}

func TestCheckWireGuard_RespectsCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	status := CheckWireGuard(ctx, WireGuardConfig{DeviceName: "wg0"})
	if status.Healthy {
		t.Fatal("expected unhealthy status when context is cancelled")
	}
	if status.Error == "" {
		t.Fatal("expected error message when context is cancelled")
	}
}

func TestShortPubKey(t *testing.T) {
	if got := shortPubKey(""); got != "" {
		t.Errorf("shortPubKey(\"\") = %q, want \"\"", got)
	}
	if got := shortPubKey("shortkey"); got != "shortkey" {
		t.Errorf("shortPubKey(\"shortkey\") = %q, want \"shortkey\"", got)
	}
	if got := shortPubKey("1234567890123456"); got != "1234567890123456" {
		t.Errorf("shortPubKey(16-char) = %q, want 16-char key", got)
	}
	if got := shortPubKey("12345678901234567890"); got != "1234567890123456..." {
		t.Errorf("shortPubKey(20-char) = %q, want \"1234567890123456...\"", got)
	}
}

func TestCheckMTLS_ReturnsCorrectTransportType(t *testing.T) {
	cfg := MTLSConfig{ServerAddr: "127.0.0.1:0"}
	status := CheckMTLS(context.Background(), cfg)

	if status.Transport != MTLS {
		t.Fatalf("expected transport %q, got %q", MTLS, status.Transport)
	}
}

func TestCheckMTLS_EmptyServerAddr(t *testing.T) {
	status := CheckMTLS(context.Background(), MTLSConfig{})
	if status.Healthy {
		t.Fatal("expected unhealthy with empty server address")
	}
	if status.Error == "" {
		t.Fatal("expected error for empty server address")
	}
}

func TestCheckMTLS_UnreachableServer(t *testing.T) {
	cfg := MTLSConfig{ServerAddr: "127.0.0.1:19999"}
	status := CheckMTLS(context.Background(), cfg)
	if status.Healthy {
		t.Fatal("expected unhealthy when server unreachable")
	}
	if status.Error == "" {
		t.Fatal("expected error for unreachable server")
	}
	if status.Details == nil {
		t.Fatal("expected Details map to be non-nil")
	}
	if status.Details["server"] != "127.0.0.1:19999" {
		t.Fatalf("expected server detail, got %q", status.Details["server"])
	}
}

func TestCheckMTLS_RespectsCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	status := CheckMTLS(ctx, MTLSConfig{ServerAddr: "127.0.0.1:19999"})
	if status.Healthy {
		t.Fatal("expected unhealthy when context is cancelled")
	}
	if status.Error == "" {
		t.Fatal("expected error when context is cancelled")
	}
}

func TestCheckMTLS_HealthyConnection(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, dir)

	serverCert, err := tls.LoadX509KeyPair(certs.ServerCert, certs.ServerKey)
	if err != nil {
		t.Fatalf("load server cert: %v", err)
	}

	tlsConfig := &tls.Config{
		Certificates: []tls.Certificate{serverCert},
		ClientAuth:   tls.NoClientCert,
		MinVersion:   tls.VersionTLS13,
	}

	ln, err := tls.Listen("tcp", "127.0.0.1:0", tlsConfig)
	if err != nil {
		t.Fatalf("tls listen: %v", err)
	}
	defer ln.Close()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			if tc, ok := conn.(*tls.Conn); ok {
				tc.Handshake()
			}
			conn.Close()
		}
	}()

	addr := ln.Addr().(*net.TCPAddr)
	cfg := MTLSConfig{
		ServerAddr: addr.String(),
		CACertPath: certs.CACert,
		CertPath:   certs.ClientCert,
		KeyPath:    certs.ClientKey,
	}

	status := CheckMTLS(context.Background(), cfg)
	if !status.Healthy {
		t.Fatalf("expected healthy mTLS connection, got error: %s", status.Error)
	}
	if status.Details["connection_latency"] == "" {
		t.Fatal("expected connection_latency detail")
	}
	if status.Details["tls_version"] != "TLS 1.3" {
		t.Fatalf("expected tls_version=\"TLS 1.3\", got %q", status.Details["tls_version"])
	}
	if status.Details["post_quantum"] != "true" {
		t.Fatalf("expected post_quantum=\"true\", got %q", status.Details["post_quantum"])
	}
	if status.Details["tls_curve"] == "" {
		t.Fatal("expected non-empty tls_curve detail")
	}
	if status.Details["server_cert_cn"] != "localhost" {
		t.Fatalf("expected server_cert_cn=localhost, got %q", status.Details["server_cert_cn"])
	}
	t.Logf("mTLS health check passed: latency=%s, tls=%s, curve=%s, pq=%s",
		status.Details["connection_latency"], status.Details["tls_version"],
		status.Details["tls_curve"], status.Details["post_quantum"])
}

func TestCheckMTLS_CNSA20_MLKEM1024_MLDSA87(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateMLDSACertFiles(t, dir)

	serverCert, err := tls.LoadX509KeyPair(certs.ServerCert, certs.ServerKey)
	if err != nil {
		t.Fatalf("load server cert: %v", err)
	}

	tlsConfig := &tls.Config{
		Certificates:     []tls.Certificate{serverCert},
		ClientAuth:       tls.NoClientCert,
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: []tls.CurveID{tls.MLKEM1024},
	}

	ln, err := tls.Listen("tcp", "127.0.0.1:0", tlsConfig)
	if err != nil {
		t.Fatalf("tls listen: %v", err)
	}
	defer ln.Close()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			if tc, ok := conn.(*tls.Conn); ok {
				tc.Handshake()
			}
			conn.Close()
		}
	}()

	addr := ln.Addr().(*net.TCPAddr)
	cfg := MTLSConfig{
		ServerAddr: addr.String(),
		CACertPath: certs.CACert,
		CertPath:   certs.ClientCert,
		KeyPath:    certs.ClientKey,
	}

	status := CheckMTLS(context.Background(), cfg)
	if !status.Healthy {
		t.Fatalf("expected healthy mTLS connection, got error: %s", status.Error)
	}
	if status.Details["tls_version"] != "TLS 1.3" {
		t.Fatalf("expected tls_version=\"TLS 1.3\", got %q", status.Details["tls_version"])
	}
	if status.Details["tls_curve"] != "MLKEM1024" {
		t.Fatalf("expected tls_curve=\"MLKEM1024\", got %q", status.Details["tls_curve"])
	}
	if status.Details["post_quantum"] != "true" {
		t.Fatalf("expected post_quantum=\"true\", got %q", status.Details["post_quantum"])
	}
	if status.Details["server_cert_sig_alg"] != x509.MLDSA87.String() {
		t.Fatalf("expected server_cert_sig_alg=%q, got %q", x509.MLDSA87.String(), status.Details["server_cert_sig_alg"])
	}
	if status.Details["post_quantum_auth"] != "true" {
		t.Fatalf("expected post_quantum_auth=\"true\", got %q", status.Details["post_quantum_auth"])
	}
}

func TestCheckMTLS_CertExpiryCheck(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, dir)

	cfg := MTLSConfig{
		ServerAddr: "127.0.0.1:19999",
		CertPath:   certs.ClientCert,
		KeyPath:    certs.ClientKey,
	}

	status := CheckMTLS(context.Background(), cfg)
	if status.Details["cert_expiry"] == "" {
		t.Fatal("expected cert_expiry detail to be populated")
	}
	if status.Details["cert_remaining"] == "" {
		t.Fatal("expected cert_remaining detail to be populated")
	}
	t.Logf("cert_expiry=%s, cert_remaining=%s",
		status.Details["cert_expiry"], status.Details["cert_remaining"])
}
