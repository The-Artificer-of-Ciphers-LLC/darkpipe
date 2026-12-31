// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"os"
	"testing"
	"time"

	"github.com/darkpipe/darkpipe/transport/mtls"
	"github.com/darkpipe/darkpipe/transport/mtls/testutil"
)

// startTestServer starts an mTLS server on a random port and returns its
// address. The server calls handler for every accepted connection.
func startTestServer(t *testing.T, certs testutil.CertFiles, handler func(net.Conn)) net.Addr {
	t.Helper()

	caPEM, err := os.ReadFile(certs.CACert)
	if err != nil {
		t.Fatalf("read CA cert: %v", err)
	}
	clientCAs := x509.NewCertPool()
	clientCAs.AppendCertsFromPEM(caPEM)

	serverCert, err := tls.LoadX509KeyPair(certs.ServerCert, certs.ServerKey)
	if err != nil {
		t.Fatalf("load server cert: %v", err)
	}

	tlsCfg := &tls.Config{
		Certificates: []tls.Certificate{serverCert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    clientCAs,
		MinVersion:   tls.VersionTLS13,
	}

	ln, err := tls.Listen("tcp", "127.0.0.1:0", tlsCfg)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	t.Cleanup(func() { ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handler(conn)
		}
	}()

	return ln.Addr()
}

func TestNewClient_ValidCerts(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, dir)

	c, err := NewClient("127.0.0.1:0", certs.CACert, certs.ClientCert, certs.ClientKey)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if c == nil {
		t.Fatal("NewClient returned nil")
	}
}

func TestNewClient_MissingCACert(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, dir)

	_, err := NewClient("127.0.0.1:0", "/nonexistent/ca.crt", certs.ClientCert, certs.ClientKey)
	if err == nil {
		t.Fatal("expected error for missing CA cert, got nil")
	}
}

func TestNewClient_MissingClientCert(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, dir)

	_, err := NewClient("127.0.0.1:0", certs.CACert, "/nonexistent/client.crt", certs.ClientKey)
	if err == nil {
		t.Fatal("expected error for missing client cert, got nil")
	}
}

func TestConnect_Success(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, dir)

	addr := startTestServer(t, certs, func(conn net.Conn) {
		defer conn.Close()
		// Echo server: just hold the connection briefly.
		buf := make([]byte, 64)
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		conn.Read(buf)
	})

	c, err := NewClient(addr.String(), certs.CACert, certs.ClientCert, certs.ClientKey)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := c.Connect(ctx)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer conn.Close()

	// Verify connection state.
	state := conn.ConnectionState()
	if !state.HandshakeComplete {
		t.Error("expected handshake to be complete")
	}
	if state.Version != tls.VersionTLS13 {
		t.Fatalf("negotiated version = 0x%04x, want TLS 1.3 (0x%04x)", state.Version, tls.VersionTLS13)
	}
	if !mtls.IsPostQuantumCurve(state.CurveID) {
		t.Fatalf("negotiated non-PQC curve %v", state.CurveID)
	}
}

func startCustomTestServer(t *testing.T, certs testutil.CertFiles, tlsCfg *tls.Config) (net.Addr, <-chan error) {
	t.Helper()

	ln, err := tls.Listen("tcp", "127.0.0.1:0", tlsCfg)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })

	errCh := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			errCh <- err
			return
		}
		defer conn.Close()
		errCh <- conn.(*tls.Conn).Handshake()
	}()

	return ln.Addr(), errCh
}

func loadCustomServerTLSConfig(t *testing.T, certs testutil.CertFiles) *tls.Config {
	t.Helper()

	caPEM, err := os.ReadFile(certs.CACert)
	if err != nil {
		t.Fatalf("read CA cert: %v", err)
	}
	clientCAs := x509.NewCertPool()
	clientCAs.AppendCertsFromPEM(caPEM)

	serverCert, err := tls.LoadX509KeyPair(certs.ServerCert, certs.ServerKey)
	if err != nil {
		t.Fatalf("load server cert: %v", err)
	}

	return &tls.Config{
		Certificates: []tls.Certificate{serverCert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    clientCAs,
	}
}

func TestConnect_RejectsTLS12Server(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, dir)

	srvCfg := loadCustomServerTLSConfig(t, certs)
	srvCfg.MinVersion = tls.VersionTLS12
	srvCfg.MaxVersion = tls.VersionTLS12

	addr, srvErrCh := startCustomTestServer(t, certs, srvCfg)

	c, err := NewClient(addr.String(), certs.CACert, certs.ClientCert, certs.ClientKey)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := c.Connect(ctx)
	if err == nil {
		conn.Close()
		t.Fatal("expected client to reject TLS 1.2-only server, but Connect succeeded")
	}

	select {
	case srvErr := <-srvErrCh:
		if srvErr == nil {
			t.Fatal("expected server handshake error for TLS 1.2-only server, got nil")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server handshake error")
	}
}

func TestConnect_RejectsClassicalOnlyTLS13Server(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, dir)

	srvCfg := loadCustomServerTLSConfig(t, certs)
	srvCfg.MinVersion = tls.VersionTLS13
	srvCfg.CurvePreferences = []tls.CurveID{tls.X25519}

	addr, srvErrCh := startCustomTestServer(t, certs, srvCfg)

	c, err := NewClient(addr.String(), certs.CACert, certs.ClientCert, certs.ClientKey)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := c.Connect(ctx)
	if err == nil {
		conn.Close()
		t.Fatal("expected client to reject classical-only TLS 1.3 server, but Connect succeeded")
	}

	select {
	case srvErr := <-srvErrCh:
		if srvErr == nil {
			t.Fatal("expected server handshake error for classical-only TLS 1.3 server, got nil")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server handshake error")
	}
}

func TestClient_CNSA20_MLKEM1024_MLDSA87(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateMLDSACertFiles(t, dir)

	srvCfg := loadCustomServerTLSConfig(t, certs)
	srvCfg.MinVersion = tls.VersionTLS13
	srvCfg.CurvePreferences = []tls.CurveID{tls.MLKEM1024}

	addr, srvErrCh := startCustomTestServer(t, certs, srvCfg)

	c, err := NewClient(addr.String(), certs.CACert, certs.ClientCert, certs.ClientKey)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := c.Connect(ctx)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer conn.Close()

	state := conn.ConnectionState()
	if state.Version != tls.VersionTLS13 {
		t.Fatalf("negotiated version = 0x%04x, want TLS 1.3 (0x%04x)", state.Version, tls.VersionTLS13)
	}
	if state.CurveID != tls.MLKEM1024 {
		t.Fatalf("negotiated curve = %v, want %v", state.CurveID, tls.MLKEM1024)
	}
	if len(state.PeerCertificates) == 0 || state.PeerCertificates[0].SignatureAlgorithm != x509.MLDSA87 {
		t.Fatalf("peer cert sig alg = %v, want %v", state.PeerCertificates[0].SignatureAlgorithm, x509.MLDSA87)
	}

	select {
	case srvErr := <-srvErrCh:
		if srvErr != nil {
			t.Fatalf("server handshake error: %v", srvErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server handshake")
	}
}
