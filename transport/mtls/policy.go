// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package mtls defines the shared post-quantum mutual TLS policy, certificate
// loading helpers, and connection-state telemetry for DarkPipe's alternative
// transport (ADR-0007).
package mtls

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"time"
)

// ConnectionInfo holds the inspected TLS and post-quantum telemetry extracted
// from a completed tls.ConnectionState.
type ConnectionInfo struct {
	TLSVersion         string
	Curve              string
	PostQuantum        bool
	NegotiatedProtocol string
	HasPeerCert        bool
	PeerCertCN         string
	PeerCertExpiry     time.Time
	PeerCertSigAlg     string
	PostQuantumAuth    bool
}

// CurvePreferences returns the canonical ADR-0007 TLS 1.3 key exchange curve
// preferences: CNSA 2.0 ML-KEM-1024 first, followed by NIST FIPS 203 ML-KEM
// hybrid curves.
func CurvePreferences() []tls.CurveID {
	return []tls.CurveID{
		tls.MLKEM1024,
		tls.SecP384r1MLKEM1024,
		tls.X25519MLKEM768,
		tls.SecP256r1MLKEM768,
	}
}

// NewBaseTLSConfig returns a *tls.Config enforcing TLS 1.3 and the canonical
// ADR-0007 post-quantum CurvePreferences.
func NewBaseTLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: CurvePreferences(),
	}
}

// LoadCAPool reads a PEM-encoded CA certificate file and returns an
// *x509.CertPool containing its certificates.
func LoadCAPool(caCertPath string) (*x509.CertPool, error) {
	caCert, err := os.ReadFile(caCertPath)
	if err != nil {
		return nil, fmt.Errorf("load CA cert %s: %w", caCertPath, err)
	}

	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caCert) {
		return nil, fmt.Errorf("failed to parse CA certificate from %s", caCertPath)
	}
	return pool, nil
}

// NewClientTLSConfig builds a strict TLS 1.3 post-quantum mTLS client config
// from the given CA certificate and client certificate/key PEM paths.
func NewClientTLSConfig(caCertPath, clientCertPath, clientKeyPath string) (*tls.Config, error) {
	rootCAs, err := LoadCAPool(caCertPath)
	if err != nil {
		return nil, err
	}

	clientCert, err := tls.LoadX509KeyPair(clientCertPath, clientKeyPath)
	if err != nil {
		return nil, fmt.Errorf("load client cert/key: %w", err)
	}

	cfg := NewBaseTLSConfig()
	cfg.Certificates = []tls.Certificate{clientCert}
	cfg.RootCAs = rootCAs
	return cfg, nil
}

// NewServerTLSConfig builds a strict TLS 1.3 post-quantum mTLS server config
// requiring and verifying client certificates against the given CA pool.
func NewServerTLSConfig(caCertPath, serverCertPath, serverKeyPath string) (*tls.Config, error) {
	clientCAs, err := LoadCAPool(caCertPath)
	if err != nil {
		return nil, err
	}

	serverCert, err := tls.LoadX509KeyPair(serverCertPath, serverKeyPath)
	if err != nil {
		return nil, fmt.Errorf("load server cert/key: %w", err)
	}

	cfg := NewBaseTLSConfig()
	cfg.Certificates = []tls.Certificate{serverCert}
	cfg.ClientAuth = tls.RequireAndVerifyClientCert
	cfg.ClientCAs = clientCAs
	return cfg, nil
}

// IsPostQuantumCurve reports whether curve is an approved post-quantum or
// hybrid ML-KEM key exchange curve per ADR-0007.
func IsPostQuantumCurve(curve tls.CurveID) bool {
	switch curve {
	case tls.MLKEM1024, tls.SecP384r1MLKEM1024, tls.X25519MLKEM768, tls.SecP256r1MLKEM768:
		return true
	default:
		return false
	}
}

// IsPostQuantumSignatureAlgorithm reports whether alg is an ML-DSA (FIPS 204)
// post-quantum certificate signature algorithm.
func IsPostQuantumSignatureAlgorithm(alg x509.SignatureAlgorithm) bool {
	switch alg {
	case x509.MLDSA44, x509.MLDSA65, x509.MLDSA87:
		return true
	default:
		return false
	}
}

// TLSVersionString formats a TLS protocol version constant as a human-readable
// string.
func TLSVersionString(version uint16) string {
	switch version {
	case tls.VersionTLS10:
		return "TLS 1.0"
	case tls.VersionTLS11:
		return "TLS 1.1"
	case tls.VersionTLS12:
		return "TLS 1.2"
	case tls.VersionTLS13:
		return "TLS 1.3"
	default:
		return fmt.Sprintf("unknown (0x%04x)", version)
	}
}

// InspectConnectionState extracts TLS version, key-exchange curve, negotiated
// ALPN protocol, and peer certificate PQC authentication telemetry from state.
func InspectConnectionState(state tls.ConnectionState) ConnectionInfo {
	info := ConnectionInfo{
		TLSVersion:         TLSVersionString(state.Version),
		Curve:              state.CurveID.String(),
		PostQuantum:        IsPostQuantumCurve(state.CurveID),
		NegotiatedProtocol: state.NegotiatedProtocol,
	}

	if len(state.PeerCertificates) > 0 {
		peerCert := state.PeerCertificates[0]
		info.HasPeerCert = true
		info.PeerCertCN = peerCert.Subject.CommonName
		info.PeerCertExpiry = peerCert.NotAfter
		info.PeerCertSigAlg = peerCert.SignatureAlgorithm.String()
		info.PostQuantumAuth = IsPostQuantumSignatureAlgorithm(peerCert.SignatureAlgorithm)
	}

	return info
}
