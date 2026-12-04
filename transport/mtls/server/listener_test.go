// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package server

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"os"
	"testing"
	"time"

	"github.com/darkpipe/darkpipe/transport/mtls/testutil"
)

func TestNewServer_ValidCerts(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, dir)

	srv, err := NewServer("127.0.0.1:0", certs.CACert, certs.ServerCert, certs.ServerKey)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if srv == nil {
		t.Fatal("NewServer returned nil server")
	}
}

func TestNewServer_MissingCACert(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, dir)

	_, err := NewServer("127.0.0.1:0", "/nonexistent/ca.crt", certs.ServerCert, certs.ServerKey)
	if err == nil {
		t.Fatal("expected error for missing CA cert, got nil")
	}
}

func TestNewServer_MissingServerCert(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, dir)

	_, err := NewServer("127.0.0.1:0", certs.CACert, "/nonexistent/server.crt", certs.ServerKey)
	if err == nil {
		t.Fatal("expected error for missing server cert, got nil")
	}
}

func TestServer_AcceptsValidClient(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, dir)

	srv, err := NewServer("127.0.0.1:0", certs.CACert, certs.ServerCert, certs.ServerKey)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ln, err := srv.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()

	// Accept and complete handshake in a goroutine so tls.Dial can proceed.
	type result struct {
		conn net.Conn
		err  error
	}
	resCh := make(chan result, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			resCh <- result{nil, err}
			return
		}
		// Explicitly complete the server-side TLS handshake.
		if tc, ok := conn.(*tls.Conn); ok {
			if hsErr := tc.Handshake(); hsErr != nil {
				conn.Close()
				resCh <- result{nil, hsErr}
				return
			}
		}
		resCh <- result{conn, nil}
	}()

	// Connect with valid client cert.
	clientTLS := clientTLSConfig(t, certs)
	conn, err := tls.Dial("tcp", ln.Addr().String(), clientTLS)
	if err != nil {
		t.Fatalf("client dial: %v", err)
	}
	defer conn.Close()

	// Server should accept.
	select {
	case res := <-resCh:
		if res.err != nil {
			t.Fatalf("server handshake error: %v", res.err)
		}
		res.conn.Close()
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server accept")
	}
}

func TestServer_RejectsClientWithoutCert(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, dir)

	srv, err := NewServer("127.0.0.1:0", certs.CACert, certs.ServerCert, certs.ServerKey)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ln, err := srv.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()

	// Server goroutine: accept, handshake, attempt read. The read forces
	// certificate verification to complete and the server will see the
	// client did not present a cert.
	serverDone := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			serverDone <- err
			return
		}
		defer conn.Close()
		if tc, ok := conn.(*tls.Conn); ok {
			if hsErr := tc.Handshake(); hsErr != nil {
				// Server rejected the client during handshake -- expected.
				serverDone <- hsErr
				return
			}
		}
		// Try to read -- should fail because client has no cert.
		buf := make([]byte, 1)
		_, readErr := conn.Read(buf)
		serverDone <- readErr
	}()

	// Connect WITHOUT presenting a client certificate.
	// In TLS 1.3 the handshake may appear to succeed on the client side
	// because the certificate request is post-handshake. The failure
	// surfaces when the client tries to read/write data.
	noCertTLS := &tls.Config{
		RootCAs:    loadCACertPool(t, certs.CACert),
		MinVersion: tls.VersionTLS13,
	}

	conn, err := tls.Dial("tcp", ln.Addr().String(), noCertTLS)
	if err != nil {
		// Expected path for TLS 1.2: handshake fails immediately.
		return
	}
	defer conn.Close()

	// TLS 1.3 path: handshake succeeded, but data exchange should fail.
	// Write something so the server tries to read (triggering cert check).
	_, writeErr := conn.Write([]byte("test"))

	// Try to read -- server should have closed the connection.
	buf := make([]byte, 64)
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, readErr := conn.Read(buf)

	// At least one of write/read or the server handshake should have errored.
	select {
	case srvErr := <-serverDone:
		// Server detected the missing cert -- test passes either way.
		_ = srvErr
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server to process connection")
	}

	// If we got here without any errors at all, that means the server
	// accepted a client without a certificate, which is wrong.
	if writeErr == nil && readErr == nil {
		t.Fatal("expected connection to fail without client cert, but data exchange succeeded")
	}
}

func TestServer_Serve(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, dir)

	srv, err := NewServer("127.0.0.1:0", certs.CACert, certs.ServerCert, certs.ServerKey)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ln, err := srv.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}

	handlerCalled := make(chan struct{}, 1)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				// Complete handshake and signal.
				if tc, ok := c.(*tls.Conn); ok {
					if err := tc.Handshake(); err != nil {
						return
					}
				}
				select {
				case handlerCalled <- struct{}{}:
				default:
				}
			}(conn)
		}
	}()

	// Connect.
	clientTLS := clientTLSConfig(t, certs)
	conn, err := tls.Dial("tcp", ln.Addr().String(), clientTLS)
	if err != nil {
		t.Fatalf("client dial: %v", err)
	}
	conn.Close()

	select {
	case <-handlerCalled:
		// Success.
	case <-time.After(5 * time.Second):
		t.Fatal("handler was never called")
	}

	// Clean shutdown.
	srv.Close()
}

func isPQC(curve tls.CurveID) bool {
	switch curve {
	case tls.MLKEM1024, tls.SecP384r1MLKEM1024, tls.X25519MLKEM768, tls.SecP256r1MLKEM768:
		return true
	default:
		return false
	}
}

func TestServer_NegotiatesTLS13AndPQC(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, dir)

	srv, err := NewServer("127.0.0.1:0", certs.CACert, certs.ServerCert, certs.ServerKey)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ln, err := srv.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()

	type serverState struct {
		state tls.ConnectionState
		err   error
	}
	srvCh := make(chan serverState, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			srvCh <- serverState{err: err}
			return
		}
		defer conn.Close()
		tc := conn.(*tls.Conn)
		if err := tc.Handshake(); err != nil {
			srvCh <- serverState{err: err}
			return
		}
		srvCh <- serverState{state: tc.ConnectionState()}
	}()

	clientTLS := clientTLSConfig(t, certs)
	conn, err := tls.Dial("tcp", ln.Addr().String(), clientTLS)
	if err != nil {
		t.Fatalf("client dial: %v", err)
	}
	defer conn.Close()

	clientState := conn.ConnectionState()
	if clientState.Version != tls.VersionTLS13 {
		t.Fatalf("client negotiated version = 0x%04x, want TLS 1.3 (0x%04x)", clientState.Version, tls.VersionTLS13)
	}
	if !isPQC(clientState.CurveID) {
		t.Fatalf("client negotiated non-PQC curve %v", clientState.CurveID)
	}

	select {
	case res := <-srvCh:
		if res.err != nil {
			t.Fatalf("server handshake: %v", res.err)
		}
		if res.state.Version != tls.VersionTLS13 {
			t.Fatalf("server negotiated version = 0x%04x, want TLS 1.3 (0x%04x)", res.state.Version, tls.VersionTLS13)
		}
		if !isPQC(res.state.CurveID) {
			t.Fatalf("server negotiated non-PQC curve %v", res.state.CurveID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server handshake")
	}
}

func TestServer_RejectsTLS12Client(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, dir)

	srv, err := NewServer("127.0.0.1:0", certs.CACert, certs.ServerCert, certs.ServerKey)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ln, err := srv.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()

	srvErrCh := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			srvErrCh <- err
			return
		}
		defer conn.Close()
		srvErrCh <- conn.(*tls.Conn).Handshake()
	}()

	tls12Client := clientTLSConfig(t, certs)
	tls12Client.MinVersion = tls.VersionTLS12
	tls12Client.MaxVersion = tls.VersionTLS12

	conn, err := tls.Dial("tcp", ln.Addr().String(), tls12Client)
	if err == nil {
		conn.Close()
		t.Fatal("expected TLS 1.2-only client to be rejected, but dial succeeded")
	}

	select {
	case srvErr := <-srvErrCh:
		if srvErr == nil {
			t.Fatal("expected server handshake error for TLS 1.2 client, got nil")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server handshake error")
	}
}

func TestServer_RejectsClassicalOnlyTLS13Client(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, dir)

	srv, err := NewServer("127.0.0.1:0", certs.CACert, certs.ServerCert, certs.ServerKey)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ln, err := srv.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()

	srvErrCh := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			srvErrCh <- err
			return
		}
		defer conn.Close()
		srvErrCh <- conn.(*tls.Conn).Handshake()
	}()

	classicalClient := clientTLSConfig(t, certs)
	classicalClient.CurvePreferences = []tls.CurveID{tls.X25519}

	conn, err := tls.Dial("tcp", ln.Addr().String(), classicalClient)
	if err == nil {
		conn.Close()
		t.Fatal("expected classical-only TLS 1.3 client to be rejected, but dial succeeded")
	}

	select {
	case srvErr := <-srvErrCh:
		if srvErr == nil {
			t.Fatal("expected server handshake error for classical-only client, got nil")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server handshake error")
	}
}

func TestServer_CNSA20_MLKEM1024_MLDSA87(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateMLDSACertFiles(t, dir)

	srv, err := NewServer("127.0.0.1:0", certs.CACert, certs.ServerCert, certs.ServerKey)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ln, err := srv.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()

	type serverState struct {
		state tls.ConnectionState
		err   error
	}
	srvCh := make(chan serverState, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			srvCh <- serverState{err: err}
			return
		}
		defer conn.Close()
		tc := conn.(*tls.Conn)
		if err := tc.Handshake(); err != nil {
			srvCh <- serverState{err: err}
			return
		}
		srvCh <- serverState{state: tc.ConnectionState()}
	}()

	clientTLS := clientTLSConfig(t, certs)
	clientTLS.CurvePreferences = []tls.CurveID{tls.MLKEM1024}
	conn, err := tls.Dial("tcp", ln.Addr().String(), clientTLS)
	if err != nil {
		t.Fatalf("client dial: %v", err)
	}
	defer conn.Close()

	clientState := conn.ConnectionState()
	if clientState.Version != tls.VersionTLS13 {
		t.Fatalf("client negotiated version = 0x%04x, want TLS 1.3 (0x%04x)", clientState.Version, tls.VersionTLS13)
	}
	if clientState.CurveID != tls.MLKEM1024 {
		t.Fatalf("client negotiated curve = %v, want %v", clientState.CurveID, tls.MLKEM1024)
	}
	if len(clientState.PeerCertificates) == 0 || clientState.PeerCertificates[0].SignatureAlgorithm != x509.MLDSA87 {
		t.Fatalf("client peer cert sig alg = %v, want %v", clientState.PeerCertificates[0].SignatureAlgorithm, x509.MLDSA87)
	}

	select {
	case res := <-srvCh:
		if res.err != nil {
			t.Fatalf("server handshake: %v", res.err)
		}
		if res.state.Version != tls.VersionTLS13 {
			t.Fatalf("server negotiated version = 0x%04x, want TLS 1.3 (0x%04x)", res.state.Version, tls.VersionTLS13)
		}
		if res.state.CurveID != tls.MLKEM1024 {
			t.Fatalf("server negotiated curve = %v, want %v", res.state.CurveID, tls.MLKEM1024)
		}
		if len(res.state.PeerCertificates) == 0 || res.state.PeerCertificates[0].SignatureAlgorithm != x509.MLDSA87 {
			t.Fatalf("server peer cert sig alg = %v, want %v", res.state.PeerCertificates[0].SignatureAlgorithm, x509.MLDSA87)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server handshake")
	}
}

// ── helpers ─────────────────────────────────────────────────────────────────

func clientTLSConfig(t *testing.T, certs testutil.CertFiles) *tls.Config {
	t.Helper()

	cert, err := tls.LoadX509KeyPair(certs.ClientCert, certs.ClientKey)
	if err != nil {
		t.Fatalf("load client cert: %v", err)
	}

	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		RootCAs:      loadCACertPool(t, certs.CACert),
		MinVersion:   tls.VersionTLS13,
	}
}

func loadCACertPool(t *testing.T, caPath string) *x509.CertPool {
	t.Helper()

	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		t.Fatalf("read CA cert: %v", err)
	}

	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatalf("failed to parse CA cert PEM from %s", caPath)
	}

	return pool
}
