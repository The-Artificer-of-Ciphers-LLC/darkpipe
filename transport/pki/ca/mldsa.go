// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package ca

import (
	"crypto/mldsa"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"
)

const (
	defaultMLDSACACommonName = "DarkPipe Internal ML-DSA-87 CA"
	defaultMLDSACAValidity   = 10 * 365 * 24 * time.Hour
	defaultMLDSALeafValidity = 30 * 24 * time.Hour
)

// MLDSACAFiles holds the file paths created by InitMLDSACA.
type MLDSACAFiles struct {
	CertPath string
	KeyPath  string
}

// LeafCertRequest describes a leaf certificate to be signed by an ML-DSA-87 CA.
type LeafCertRequest struct {
	CommonName  string
	DNSNames    []string
	IPAddresses []net.IP
	Validity    time.Duration
	ExtKeyUsage []x509.ExtKeyUsage
	CertPath    string
	KeyPath     string
}

// InitMLDSACA generates a fresh ML-DSA-87 (FIPS 204) root CA key pair and
// self-signed X.509 v3 CA certificate, writing ca.crt (0644) and PKCS#8
// ca.key (0600) into certDir (0700).
func InitMLDSACA(certDir, commonName string, validity time.Duration) (*MLDSACAFiles, error) {
	if certDir == "" {
		return nil, fmt.Errorf("certificate directory is required")
	}
	if commonName == "" {
		commonName = defaultMLDSACACommonName
	}
	if validity <= 0 {
		validity = defaultMLDSACAValidity
	}

	if err := os.MkdirAll(certDir, 0700); err != nil {
		return nil, fmt.Errorf("create CA directory: %w", err)
	}
	if err := os.Chmod(certDir, 0700); err != nil {
		return nil, fmt.Errorf("set CA directory permissions: %w", err)
	}

	caKey, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		return nil, fmt.Errorf("generate ML-DSA-87 CA key: %w", err)
	}

	serial, err := randomSerialNumber()
	if err != nil {
		return nil, err
	}

	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   commonName,
			Organization: []string{"DarkPipe"},
		},
		NotBefore:             now.Add(-1 * time.Minute),
		NotAfter:              now.Add(validity),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}

	certDER, err := x509.CreateCertificate(rand.Reader, template, template, caKey.PublicKey(), caKey)
	if err != nil {
		return nil, fmt.Errorf("create ML-DSA-87 CA certificate: %w", err)
	}

	certPath := filepath.Join(certDir, "ca.crt")
	keyPath := filepath.Join(certDir, "ca.key")

	if err := writePEMFile(certPath, "CERTIFICATE", certDER, 0644); err != nil {
		return nil, fmt.Errorf("write CA certificate: %w", err)
	}

	if err := writePKCS8PrivateKey(keyPath, caKey); err != nil {
		return nil, fmt.Errorf("write CA private key: %w", err)
	}

	return &MLDSACAFiles{
		CertPath: certPath,
		KeyPath:  keyPath,
	}, nil
}

// IssueMLDSACertificate loads an ML-DSA-87 CA certificate and PKCS#8 private
// key, generates a fresh ML-DSA-87 key pair for the leaf, signs an X.509 v3
// leaf certificate, and writes the certificate (0644) and key (0600) to disk.
func IssueMLDSACertificate(caCertPath, caKeyPath string, req LeafCertRequest) error {
	if req.CertPath == "" || req.KeyPath == "" {
		return fmt.Errorf("leaf certificate and key output paths are required")
	}

	caCert, err := loadCertificate(caCertPath)
	if err != nil {
		return fmt.Errorf("load CA certificate: %w", err)
	}

	caKey, err := loadMLDSAPrivateKey(caKeyPath)
	if err != nil {
		return fmt.Errorf("load CA private key: %w", err)
	}

	leafKey, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		return fmt.Errorf("generate ML-DSA-87 leaf key: %w", err)
	}

	serial, err := randomSerialNumber()
	if err != nil {
		return err
	}

	validity := req.Validity
	if validity <= 0 {
		validity = defaultMLDSALeafValidity
	}

	extKeyUsage := req.ExtKeyUsage
	if len(extKeyUsage) == 0 {
		extKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}
	}

	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   req.CommonName,
			Organization: []string{"DarkPipe"},
		},
		NotBefore:             now.Add(-1 * time.Minute),
		NotAfter:              now.Add(validity),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           extKeyUsage,
		BasicConstraintsValid: true,
		DNSNames:              req.DNSNames,
		IPAddresses:           req.IPAddresses,
	}

	certDER, err := x509.CreateCertificate(rand.Reader, template, caCert, leafKey.PublicKey(), caKey)
	if err != nil {
		return fmt.Errorf("sign ML-DSA-87 leaf certificate: %w", err)
	}

	if err := writePEMFile(req.CertPath, "CERTIFICATE", certDER, 0644); err != nil {
		return fmt.Errorf("write leaf certificate: %w", err)
	}

	if err := writePKCS8PrivateKey(req.KeyPath, leafKey); err != nil {
		return fmt.Errorf("write leaf private key: %w", err)
	}

	return nil
}

func randomSerialNumber() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return nil, fmt.Errorf("generate serial number: %w", err)
	}
	return serial, nil
}

func loadCertificate(certPath string) (*x509.Certificate, error) {
	data, err := os.ReadFile(certPath)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("no CERTIFICATE PEM block found")
	}
	return x509.ParseCertificate(block.Bytes)
}

func loadMLDSAPrivateKey(keyPath string) (*mldsa.PrivateKey, error) {
	data, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("no PEM block found in private key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse PKCS#8 private key: %w", err)
	}
	key, ok := parsed.(*mldsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("expected *mldsa.PrivateKey, got %T", parsed)
	}
	return key, nil
}

func writePKCS8PrivateKey(path string, key *mldsa.PrivateKey) error {
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return fmt.Errorf("marshal PKCS#8 private key: %w", err)
	}
	return writePEMFile(path, "PRIVATE KEY", keyDER, 0600)
}

func writePEMFile(path, blockType string, derBytes []byte, perm os.FileMode) error {
	pemBytes := pem.EncodeToMemory(&pem.Block{
		Type:  blockType,
		Bytes: derBytes,
	})
	if err := os.WriteFile(path, pemBytes, perm); err != nil {
		return err
	}
	return os.Chmod(path, perm)
}
