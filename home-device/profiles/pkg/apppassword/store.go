// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 The Artificer of Ciphers, LLC

package apppassword

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AppPassword represents a stored app-specific password.
type AppPassword struct {
	ID             string // UUIDv7; for Stalwart, its object id and the address
	Email          string // User email (e.g., user@example.com)
	DeviceName     string // Human label (e.g., "iPhone 15", "Thunderbird Desktop")
	HashedPassword string // Bcrypt hash (empty for Stalwart, which keeps its own)
	CreatedAt      time.Time
	LastUsedAt     time.Time // Updated on successful auth
}

// Store defines the interface for app password storage backends.
type Store interface {
	// Create generates and stores a new app password.
	Create(email, deviceName, plainPassword string) (*AppPassword, error)

	// List returns all app passwords for a given email.
	List(email string) ([]AppPassword, error)

	// Revoke removes an app password by ID.
	Revoke(id string) error

	// Verify checks if a plain password is valid for the given email.
	// Returns true if valid, updates LastUsedAt on success.
	Verify(email, plainPassword string) (bool, error)
}

// SecretIssuer is implemented by stores whose mail server generates app
// passwords itself (Stalwart 1.x). Callers use Issue instead of Create when
// a store implements it: Issue creates the app password and returns the
// secret, which the server shows only once and cannot take from elsewhere.
type SecretIssuer interface {
	Issue(email, deviceName string) (*AppPassword, string, error)
}

// Config configures an app password Store backend.
type Config struct {
	Backend   string
	StorePath string
	Stalwart  StalwartConfig
}

// Open constructs a Store for the configured backend.
func Open(cfg Config) (Store, error) {
	switch cfg.Backend {
	case "dovecot", "postfix-dovecot":
		return newFileStore(cfg.StorePath, "dovecot-app-passwords", "{BLF-CRYPT}"), nil
	case "maddy":
		// Maddy's auth.pass_table wants "<algorithm>:<hash>" and refuses
		// Dovecot-style "{SCHEME}" prefixes with "no hash tag".
		return newFileStore(cfg.StorePath, "maddy-app-passwords", "bcrypt:"), nil
	case "stalwart":
		return NewStalwartStoreWithConfig(cfg.Stalwart), nil
	default:
		return nil, fmt.Errorf("unknown app password backend: %s (supported: stalwart, dovecot, maddy, postfix-dovecot)", cfg.Backend)
	}
}

// writePasswdFile atomically writes an auth password file in `email:<scheme>hash` format,
// where scheme is "{BLF-CRYPT}" for Dovecot or "bcrypt:" for Maddy.
func writePasswdFile(path, scheme string, passwords []AppPassword) error {
	var b strings.Builder
	for _, pw := range passwords {
		fmt.Fprintf(&b, "%s:%s%s\n", pw.Email, scheme, pw.HashedPassword)
	}
	return writeFileAtomic(path, []byte(b.String()), 0644)
}

// writeJSONFile atomically writes a JSON-encoded value to path with mode 0600.
func writeJSONFile(path string, v any) error {
	payload, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("encode json: %w", err)
	}
	payload = append(payload, '\n')
	return writeFileAtomic(path, payload, 0600)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".app-passwords-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename temp file: %w", err)
	}
	cleanup = false
	return nil
}
