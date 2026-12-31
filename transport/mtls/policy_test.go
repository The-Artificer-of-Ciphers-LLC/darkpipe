// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package mtls

import (
	"crypto/tls"
	"crypto/x509"
	"os"
	"path/filepath"
	"testing"

	"github.com/darkpipe/darkpipe/transport/mtls/testutil"
)

func TestCurvePreferences(t *testing.T) {
	got := CurvePreferences()
	want := []tls.CurveID{
		tls.MLKEM1024,
		tls.SecP384r1MLKEM1024,
		tls.X25519MLKEM768,
		tls.SecP256r1MLKEM768,
	}

	if len(got) != len(want) {
		t.Fatalf("len(CurvePreferences()) = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("CurvePreferences()[%d] = %v, want %v", i, got[i], want[i])
		}
	}

	// Mutating the returned slice must not affect subsequent calls.
	got[0] = tls.X25519
	if CurvePreferences()[0] != tls.MLKEM1024 {
		t.Fatal("CurvePreferences() returned shared mutable slice")
	}
}

func TestIsPostQuantumCurve(t *testing.T) {
	tests := []struct {
		curve tls.CurveID
		want  bool
	}{
		{tls.MLKEM1024, true},
		{tls.SecP384r1MLKEM1024, true},
		{tls.X25519MLKEM768, true},
		{tls.SecP256r1MLKEM768, true},
		{tls.X25519, false},
		{tls.CurveP256, false},
		{tls.CurveP384, false},
		{0, false},
	}

	for _, tt := range tests {
		if got := IsPostQuantumCurve(tt.curve); got != tt.want {
			t.Errorf("IsPostQuantumCurve(%v) = %v, want %v", tt.curve, got, tt.want)
		}
	}
}

func TestIsPostQuantumSignatureAlgorithm(t *testing.T) {
	tests := []struct {
		alg  x509.SignatureAlgorithm
		want bool
	}{
		{x509.MLDSA44, true},
		{x509.MLDSA65, true},
		{x509.MLDSA87, true},
		{x509.ECDSAWithSHA384, false},
		{x509.SHA256WithRSA, false},
		{x509.UnknownSignatureAlgorithm, false},
	}

	for _, tt := range tests {
		if got := IsPostQuantumSignatureAlgorithm(tt.alg); got != tt.want {
			t.Errorf("IsPostQuantumSignatureAlgorithm(%v) = %v, want %v", tt.alg, got, tt.want)
		}
	}
}

func TestTLSVersionString(t *testing.T) {
	tests := []struct {
		version uint16
		want    string
	}{
		{tls.VersionTLS10, "TLS 1.0"},
		{tls.VersionTLS11, "TLS 1.1"},
		{tls.VersionTLS12, "TLS 1.2"},
		{tls.VersionTLS13, "TLS 1.3"},
		{0x0999, "unknown (0x0999)"},
	}

	for _, tt := range tests {
		if got := TLSVersionString(tt.version); got != tt.want {
			t.Errorf("TLSVersionString(0x%04x) = %q, want %q", tt.version, got, tt.want)
		}
	}
}

func TestLoadCAPool_ValidAndInvalid(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, dir)

	pool, err := LoadCAPool(certs.CACert)
	if err != nil {
		t.Fatalf("LoadCAPool(valid): %v", err)
	}
	if pool == nil {
		t.Fatal("LoadCAPool returned nil pool")
	}

	if _, err := LoadCAPool(filepath.Join(dir, "missing.crt")); err == nil {
		t.Fatal("expected error for missing CA file")
	}

	badPEM := filepath.Join(dir, "bad.crt")
	if err := os.WriteFile(badPEM, []byte("not a pem"), 0600); err != nil {
		t.Fatalf("write bad.crt: %v", err)
	}
	if _, err := LoadCAPool(badPEM); err == nil {
		t.Fatal("expected error for invalid PEM CA file")
	}
}

func TestNewClientAndServerTLSConfig(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateCertFiles(t, dir)

	cliCfg, err := NewClientTLSConfig(certs.CACert, certs.ClientCert, certs.ClientKey)
	if err != nil {
		t.Fatalf("NewClientTLSConfig: %v", err)
	}
	if cliCfg.MinVersion != tls.VersionTLS13 {
		t.Errorf("client MinVersion = 0x%04x, want TLS 1.3", cliCfg.MinVersion)
	}
	if cliCfg.RootCAs == nil || len(cliCfg.Certificates) != 1 {
		t.Errorf("client config missing RootCAs or Certificates")
	}

	srvCfg, err := NewServerTLSConfig(certs.CACert, certs.ServerCert, certs.ServerKey)
	if err != nil {
		t.Fatalf("NewServerTLSConfig: %v", err)
	}
	if srvCfg.MinVersion != tls.VersionTLS13 {
		t.Errorf("server MinVersion = 0x%04x, want TLS 1.3", srvCfg.MinVersion)
	}
	if srvCfg.ClientAuth != tls.RequireAndVerifyClientCert {
		t.Errorf("server ClientAuth = %v, want RequireAndVerifyClientCert", srvCfg.ClientAuth)
	}
	if srvCfg.ClientCAs == nil || len(srvCfg.Certificates) != 1 {
		t.Errorf("server config missing ClientCAs or Certificates")
	}
}

func TestInspectConnectionState(t *testing.T) {
	dir := t.TempDir()
	certs := testutil.GenerateMLDSACertFiles(t, dir)

	pair, err := tls.LoadX509KeyPair(certs.ServerCert, certs.ServerKey)
	if err != nil {
		t.Fatalf("load ML-DSA keypair: %v", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatalf("parse leaf cert: %v", err)
	}

	info := InspectConnectionState(tls.ConnectionState{
		Version:            tls.VersionTLS13,
		CurveID:            tls.MLKEM1024,
		NegotiatedProtocol: "h2",
		PeerCertificates:   []*x509.Certificate{leaf},
	})

	if info.TLSVersion != "TLS 1.3" {
		t.Errorf("TLSVersion = %q, want TLS 1.3", info.TLSVersion)
	}
	if info.Curve != tls.MLKEM1024.String() {
		t.Errorf("Curve = %q, want %q", info.Curve, tls.MLKEM1024.String())
	}
	if !info.PostQuantum {
		t.Error("expected PostQuantum=true")
	}
	if info.NegotiatedProtocol != "h2" {
		t.Errorf("NegotiatedProtocol = %q, want h2", info.NegotiatedProtocol)
	}
	if !info.HasPeerCert {
		t.Fatal("expected HasPeerCert=true")
	}
	if info.PeerCertCN != leaf.Subject.CommonName {
		t.Errorf("PeerCertCN = %q, want %q", info.PeerCertCN, leaf.Subject.CommonName)
	}
	if info.PeerCertSigAlg != x509.MLDSA87.String() {
		t.Errorf("PeerCertSigAlg = %q, want %q", info.PeerCertSigAlg, x509.MLDSA87.String())
	}
	if !info.PostQuantumAuth {
		t.Error("expected PostQuantumAuth=true")
	}
}
