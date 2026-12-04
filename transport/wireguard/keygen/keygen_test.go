// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package keygen

import (
	"os/exec"
	"testing"
)

func TestGenerateKeyPair(t *testing.T) {
	// Skip test if wg binary is not available
	if _, err := exec.LookPath("wg"); err != nil {
		t.Skip("wg command not found, skipping test (install wireguard-tools)")
	}

	privateKey, publicKey, err := GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair failed: %v", err)
	}

	// Verify private key
	if privateKey == "" {
		t.Error("private key is empty")
	}
	if len(privateKey) != 44 {
		t.Errorf("private key has incorrect length: got %d, want 44", len(privateKey))
	}

	// Verify public key
	if publicKey == "" {
		t.Error("public key is empty")
	}
	if len(publicKey) != 44 {
		t.Errorf("public key has incorrect length: got %d, want 44", len(publicKey))
	}

	// Verify keys are different
	if privateKey == publicKey {
		t.Error("private key and public key are the same")
	}

	t.Logf("Generated keys:\nPrivate: %s\nPublic: %s", privateKey, publicKey)
}

func TestGeneratePreSharedKey(t *testing.T) {
	psk1, err := GeneratePreSharedKey()
	if err != nil {
		t.Fatalf("GeneratePreSharedKey failed: %v", err)
	}

	if len(psk1) != 44 {
		t.Errorf("pre-shared key has incorrect length: got %d, want 44", len(psk1))
	}

	if err := ValidatePreSharedKey(psk1); err != nil {
		t.Errorf("ValidatePreSharedKey failed for generated PSK: %v", err)
	}

	psk2, err := GeneratePreSharedKey()
	if err != nil {
		t.Fatalf("second GeneratePreSharedKey failed: %v", err)
	}
	if psk1 == psk2 {
		t.Error("two calls to GeneratePreSharedKey produced identical keys")
	}
}

func TestValidatePreSharedKey(t *testing.T) {
	validPSK, err := GeneratePreSharedKey()
	if err != nil {
		t.Fatalf("GeneratePreSharedKey failed: %v", err)
	}

	allZeros := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	shortKey := "AAAA"
	badBase64 := "not-valid-base64!!!"

	tests := []struct {
		name    string
		psk     string
		wantErr bool
	}{
		{name: "valid", psk: validPSK, wantErr: false},
		{name: "empty", psk: "", wantErr: true},
		{name: "bad base64", psk: badBase64, wantErr: true},
		{name: "wrong length", psk: shortKey, wantErr: true},
		{name: "all zeros", psk: allZeros, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidatePreSharedKey(tc.psk)
			if (err != nil) != tc.wantErr {
				t.Errorf("ValidatePreSharedKey(%q) error = %v, wantErr %v", tc.psk, err, tc.wantErr)
			}
		})
	}
}

func TestGenerateKeyPairWithoutWG(t *testing.T) {
	// This test verifies error handling when wg is not available
	// We can't actually test this without removing wg from PATH
	// So we'll skip if wg is available
	if _, err := exec.LookPath("wg"); err == nil {
		t.Skip("wg command is available, cannot test error case")
	}

	_, _, err := GenerateKeyPair()
	if err == nil {
		t.Error("expected error when wg is not available, got nil")
	}
}
