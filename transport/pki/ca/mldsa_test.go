// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package ca

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestInitMLDSACAAndIssueCertificate(t *testing.T) {
	dir := t.TempDir()
	caDir := filepath.Join(dir, "ca")

	caFiles, err := InitMLDSACA(caDir, "", 0)
	if err != nil {
		t.Fatalf("InitMLDSACA: %v", err)
	}

	// Verify directory and key permissions.
	dirInfo, err := os.Stat(caDir)
	if err != nil {
		t.Fatalf("stat caDir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0700 {
		t.Errorf("caDir perm = %o, want 0700", perm)
	}

	caKeyInfo, err := os.Stat(caFiles.KeyPath)
	if err != nil {
		t.Fatalf("stat ca.key: %v", err)
	}
	if perm := caKeyInfo.Mode().Perm(); perm != 0600 {
		t.Errorf("ca.key perm = %o, want 0600", perm)
	}

	caCert, err := loadCertificate(caFiles.CertPath)
	if err != nil {
		t.Fatalf("load CA cert: %v", err)
	}
	if !caCert.IsCA {
		t.Error("expected CA cert IsCA = true")
	}
	if caCert.Subject.CommonName != defaultMLDSACACommonName {
		t.Errorf("CA CN = %q, want %q", caCert.Subject.CommonName, defaultMLDSACACommonName)
	}
	if caCert.PublicKeyAlgorithm != x509.MLDSA {
		t.Errorf("CA PublicKeyAlgorithm = %v, want %v", caCert.PublicKeyAlgorithm, x509.MLDSA)
	}
	if caCert.SignatureAlgorithm != x509.MLDSA87 {
		t.Errorf("CA SignatureAlgorithm = %v, want %v", caCert.SignatureAlgorithm, x509.MLDSA87)
	}

	// Issue a leaf certificate.
	leafCertPath := filepath.Join(dir, "leaf.crt")
	leafKeyPath := filepath.Join(dir, "leaf.key")

	err = IssueMLDSACertificate(caFiles.CertPath, caFiles.KeyPath, LeafCertRequest{
		CommonName:  "relay.darkpipe.internal",
		DNSNames:    []string{"localhost", "relay.darkpipe.internal"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		CertPath:    leafCertPath,
		KeyPath:     leafKeyPath,
	})
	if err != nil {
		t.Fatalf("IssueMLDSACertificate: %v", err)
	}

	leafKeyInfo, err := os.Stat(leafKeyPath)
	if err != nil {
		t.Fatalf("stat leaf.key: %v", err)
	}
	if perm := leafKeyInfo.Mode().Perm(); perm != 0600 {
		t.Errorf("leaf.key perm = %o, want 0600", perm)
	}

	leafCert, err := loadCertificate(leafCertPath)
	if err != nil {
		t.Fatalf("load leaf cert: %v", err)
	}
	if leafCert.PublicKeyAlgorithm != x509.MLDSA {
		t.Errorf("leaf PublicKeyAlgorithm = %v, want %v", leafCert.PublicKeyAlgorithm, x509.MLDSA)
	}
	if leafCert.SignatureAlgorithm != x509.MLDSA87 {
		t.Errorf("leaf SignatureAlgorithm = %v, want %v", leafCert.SignatureAlgorithm, x509.MLDSA87)
	}

	// CheckCertExpiry should parse the ML-DSA-87 leaf certificate cleanly.
	expiry, err := CheckCertExpiry(leafCertPath)
	if err != nil {
		t.Fatalf("CheckCertExpiry: %v", err)
	}
	if time.Until(expiry) < 29*24*time.Hour {
		t.Errorf("leaf expiry %v is earlier than expected", expiry)
	}

	// tls.LoadX509KeyPair should load the ML-DSA-87 cert + PKCS#8 key.
	if _, err := tls.LoadX509KeyPair(leafCertPath, leafKeyPath); err != nil {
		t.Fatalf("tls.LoadX509KeyPair: %v", err)
	}

	// Verify X.509 chain against the ML-DSA-87 CA.
	caPEM, err := os.ReadFile(caFiles.CertPath)
	if err != nil {
		t.Fatalf("read CA cert: %v", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		t.Fatal("failed to append CA cert to pool")
	}

	leafPEM, err := os.ReadFile(leafCertPath)
	if err != nil {
		t.Fatalf("read leaf cert: %v", err)
	}
	block, _ := pem.Decode(leafPEM)
	if block == nil {
		t.Fatal("expected PEM block in leaf cert")
	}
	parsedLeaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse leaf cert: %v", err)
	}

	chains, err := parsedLeaf.Verify(x509.VerifyOptions{
		Roots:     roots,
		DNSName:   "relay.darkpipe.internal",
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	if err != nil {
		t.Fatalf("leaf X.509 chain verification failed: %v", err)
	}
	if len(chains) == 0 {
		t.Fatal("expected at least one verified certificate chain")
	}
}
