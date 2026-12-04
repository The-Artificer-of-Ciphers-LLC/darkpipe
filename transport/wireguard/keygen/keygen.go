// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package keygen

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os/exec"
	"strings"
)

// GenerateKeyPair generates a WireGuard private/public keypair using the wg CLI.
// Returns base64-encoded private and public keys.
// Requires wireguard-tools to be installed (wg command available).
func GenerateKeyPair() (privateKey, publicKey string, err error) {
	// Check if wg command is available
	if _, err := exec.LookPath("wg"); err != nil {
		return "", "", fmt.Errorf("wg command not found: install wireguard-tools (apt install wireguard-tools)")
	}

	// Generate private key using wg genkey
	genKeyCmd := exec.Command("wg", "genkey")
	var privKeyOut bytes.Buffer
	genKeyCmd.Stdout = &privKeyOut
	if err := genKeyCmd.Run(); err != nil {
		return "", "", fmt.Errorf("failed to generate private key: %w", err)
	}
	privateKey = strings.TrimSpace(privKeyOut.String())

	// Generate public key from private key using wg pubkey
	pubKeyCmd := exec.Command("wg", "pubkey")
	pubKeyCmd.Stdin = strings.NewReader(privateKey)
	var pubKeyOut bytes.Buffer
	pubKeyCmd.Stdout = &pubKeyOut
	if err := pubKeyCmd.Run(); err != nil {
		return "", "", fmt.Errorf("failed to generate public key: %w", err)
	}
	publicKey = strings.TrimSpace(pubKeyOut.String())

	return privateKey, publicKey, nil
}

// GeneratePreSharedKey generates a 256-bit WireGuard pre-shared key using crypto/rand.
// Returns a 44-character base64.StdEncoding-encoded key providing symmetric quantum resistance.
func GeneratePreSharedKey() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("failed to generate pre-shared key: %w", err)
	}
	return base64.StdEncoding.EncodeToString(raw[:]), nil
}

// ValidatePreSharedKey validates a base64-encoded 256-bit WireGuard pre-shared key.
// It checks that psk is valid base64.StdEncoding, decodes to exactly 32 bytes,
// and is not all-zero bytes.
func ValidatePreSharedKey(psk string) error {
	decoded, err := base64.StdEncoding.DecodeString(psk)
	if err != nil {
		return fmt.Errorf("invalid base64 pre-shared key: %w", err)
	}
	if len(decoded) != 32 {
		return fmt.Errorf("invalid pre-shared key length: got %d bytes, want 32", len(decoded))
	}
	var zero byte
	for _, b := range decoded {
		zero |= b
	}
	if zero == 0 {
		return fmt.Errorf("invalid pre-shared key: key must not be all zeros")
	}
	return nil
}
