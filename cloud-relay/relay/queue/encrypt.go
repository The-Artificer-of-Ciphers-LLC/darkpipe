// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


// Package queue provides encrypted in-memory message queuing with background
// delivery for handling offline home devices.
package queue

import (
	"bytes"
	"fmt"
	"hash/crc32"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"

	"filippo.io/age"
)

// Identity wraps an age identity (hybrid post-quantum ML-KEM-768+X25519 or
// legacy classical X25519) along with its recipient and serialized key string.
type Identity struct {
	identity    age.Identity
	recipient   age.Recipient
	raw         string
	postQuantum bool
}

// Unwrap implements age.Identity by delegating to the underlying age identity.
func (i *Identity) Unwrap(stanzas []*age.Stanza) ([]byte, error) {
	return i.identity.Unwrap(stanzas)
}

// Recipient returns the age.Recipient corresponding to this identity.
func (i *Identity) Recipient() age.Recipient {
	return i.recipient
}

// String returns the serialized age secret key string.
func (i *Identity) String() string {
	return i.raw
}

// IsPostQuantum reports whether this identity uses post-quantum hybrid
// ML-KEM-768+X25519 encryption.
func (i *Identity) IsPostQuantum() bool {
	return i.postQuantum
}

// GenerateIdentity creates a new post-quantum hybrid ML-KEM-768+X25519 age keypair.
func GenerateIdentity() (*Identity, error) {
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		return nil, fmt.Errorf("generate identity: %w", err)
	}
	return &Identity{
		identity:    id,
		recipient:   id.Recipient(),
		raw:         id.String(),
		postQuantum: true,
	}, nil
}

// LoadOrCreateIdentity loads an age identity from the specified path,
// or creates a new post-quantum hybrid identity if the file doesn't exist.
// Supports both hybrid ML-KEM-768+X25519 keys and legacy classical X25519 keys.
// The identity file is created with 0600 permissions to protect the private key.
func LoadOrCreateIdentity(path string) (*Identity, error) {
	// Try to load existing identity
	data, err := os.ReadFile(path)
	if err == nil {
		s := strings.TrimSpace(string(data))
		if id, parseErr := age.ParseHybridIdentity(s); parseErr == nil {
			return &Identity{
				identity:    id,
				recipient:   id.Recipient(),
				raw:         id.String(),
				postQuantum: true,
			}, nil
		}
		if id, parseErr := age.ParseX25519Identity(s); parseErr == nil {
			log.Println("WARNING: Loaded legacy classical X25519 queue identity; rotate queue key file after queue drains to enable post-quantum ML-KEM-768+X25519 encryption")
			return &Identity{
				identity:    id,
				recipient:   id.Recipient(),
				raw:         id.String(),
				postQuantum: false,
			}, nil
		} else {
			return nil, fmt.Errorf("parse identity from %s: %w", path, parseErr)
		}
	}

	// If file doesn't exist, generate new identity
	if !os.IsNotExist(err) {
		return nil, fmt.Errorf("read identity file %s: %w", path, err)
	}

	// Generate new identity
	identity, err := GenerateIdentity()
	if err != nil {
		return nil, err
	}

	// Ensure parent directory exists (fresh /data volumes)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, fmt.Errorf("create identity directory for %s: %w", path, err)
	}

	// Write to file with 0600 permissions
	if err := os.WriteFile(path, []byte(identity.String()), 0600); err != nil {
		return nil, fmt.Errorf("write identity to %s: %w", path, err)
	}

	return identity, nil
}

// Encrypt encrypts data using age and returns the ciphertext and CRC32 checksum.
func Encrypt(data []byte, recipient age.Recipient) ([]byte, uint32, error) {
	buf := &bytes.Buffer{}

	w, err := age.Encrypt(buf, recipient)
	if err != nil {
		return nil, 0, fmt.Errorf("create age encryptor: %w", err)
	}

	if _, err := w.Write(data); err != nil {
		return nil, 0, fmt.Errorf("write plaintext: %w", err)
	}

	if err := w.Close(); err != nil {
		return nil, 0, fmt.Errorf("close age encryptor: %w", err)
	}

	ciphertext := buf.Bytes()
	checksum := crc32.ChecksumIEEE(ciphertext)

	return ciphertext, checksum, nil
}

// Decrypt decrypts age-encrypted data after verifying the CRC32 checksum.
// Returns an error if the checksum doesn't match or decryption fails.
func Decrypt(encrypted []byte, checksum uint32, identity age.Identity) ([]byte, error) {
	// Fast rejection: verify CRC32 first
	actualChecksum := crc32.ChecksumIEEE(encrypted)
	if actualChecksum != checksum {
		return nil, fmt.Errorf("checksum mismatch: expected %d, got %d", checksum, actualChecksum)
	}

	// Decrypt
	r, err := age.Decrypt(bytes.NewReader(encrypted), identity)
	if err != nil {
		// Poly1305 MAC failure indicates corruption or tampering
		return nil, fmt.Errorf("age decrypt (possible corruption/tampering): %w", err)
	}

	plaintext, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read decrypted data: %w", err)
	}

	return plaintext, nil
}
