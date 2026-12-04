// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 The Artificer of Ciphers, LLC

package forward

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"os"
	"testing"
	"time"

	"github.com/darkpipe/darkpipe/transport/mtls/testutil"
)

func TestNewMTLSDialer_ValidCerts(t *testing.T) {
	t.Parallel()

	certs := testutil.GenerateCertFiles(t, t.TempDir())
	dialer, err := NewMTLSDialer(certs.CACert, certs.ClientCert, certs.ClientKey, "127.0.0.1:10000")
	if err != nil {
		t.Fatalf("NewMTLSDialer: %v", err)
	}
	if dialer == nil {
		t.Fatal("NewMTLSDialer returned nil")
	}
}

func TestNewMTLSDialer_InvalidCertPaths(t *testing.T) {
	t.Parallel()

	certs := testutil.GenerateCertFiles(t, t.TempDir())
	tests := []struct {
		name       string
		caCert     string
		clientCert string
		clientKey  string
	}{
		{"missing CA cert", "/nonexistent/ca.pem", certs.ClientCert, certs.ClientKey},
		{"missing client cert", certs.CACert, "/nonexistent/client.pem", certs.ClientKey},
		{"missing client key", certs.CACert, certs.ClientCert, "/nonexistent/key.pem"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := NewMTLSDialer(tt.caCert, tt.clientCert, tt.clientKey, "127.0.0.1:10000"); err == nil {
				t.Fatal("expected error for invalid cert path, got nil")
			}
		})
	}
}

func TestMTLSDialer_DialContext_Loopback(t *testing.T) {
	t.Parallel()

	certs := testutil.GenerateCertFiles(t, t.TempDir())
	serverCert, err := tls.LoadX509KeyPair(certs.ServerCert, certs.ServerKey)
	if err != nil {
		t.Fatalf("load server cert: %v", err)
	}
	caPEM, err := os.ReadFile(certs.CACert)
	if err != nil {
		t.Fatalf("read CA cert: %v", err)
	}
	caPool := x509.NewCertPool()
	if !caPool.AppendCertsFromPEM(caPEM) {
		t.Fatal("append CA cert")
	}

	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{serverCert},
		ClientCAs:    caPool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
	})
	if err != nil {
		t.Fatalf("tls.Listen: %v", err)
	}
	defer ln.Close()

	accepted := make(chan struct{}, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		if tlsConn, ok := conn.(*tls.Conn); ok {
			_ = tlsConn.Handshake()
		}
		accepted <- struct{}{}
	}()

	dialer, err := NewMTLSDialer(certs.CACert, certs.ClientCert, certs.ClientKey, ln.Addr().String())
	if err != nil {
		t.Fatalf("NewMTLSDialer: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	conn, err := dialer.DialContext(ctx)
	if err != nil {
		t.Fatalf("DialContext: %v", err)
	}
	conn.Close()

	select {
	case <-accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not accept mTLS connection")
	}
}

func TestMTLSDialer_DialContext_FailsFastOnClosedPort(t *testing.T) {
	t.Parallel()

	certs := testutil.GenerateCertFiles(t, t.TempDir())

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	closedAddr := ln.Addr().String()
	ln.Close()

	dialer, err := NewMTLSDialer(certs.CACert, certs.ClientCert, certs.ClientKey, closedAddr)
	if err != nil {
		t.Fatalf("NewMTLSDialer: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	start := time.Now()
	_, err = dialer.DialContext(ctx)
	if err == nil {
		t.Fatal("expected error dialing closed port, got nil")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("DialContext took %s, expected fast single-attempt failure", elapsed)
	}
}

func TestWireGuardDialer_DialContext_LoopbackAndFailure(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()

	accepted := make(chan struct{}, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			conn.Close()
			accepted <- struct{}{}
		}
	}()

	dialer := NewWireGuardDialer(addr)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	conn, err := dialer.DialContext(ctx)
	if err != nil {
		t.Fatalf("DialContext: %v", err)
	}
	conn.Close()

	select {
	case <-accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not accept TCP connection")
	}

	ln.Close()
	if _, err := dialer.DialContext(ctx); err == nil {
		t.Fatal("expected error after listener closed, got nil")
	}
}
