// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package apppassword

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AppPassword represents a stored app-specific password.
type AppPassword struct {
	ID             string    // UUIDv7
	Email          string    // User email (e.g., user@example.com)
	DeviceName     string    // Human label (e.g., "iPhone 15", "Thunderbird Desktop")
	HashedPassword string    // Bcrypt hash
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

// writePasswdFile atomically writes an auth password file in `email:{SCHEME}hash` format.
func writePasswdFile(path, scheme string, passwords []AppPassword) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}

	var b strings.Builder
	for _, pw := range passwords {
		fmt.Fprintf(&b, "%s:%s%s\n", pw.Email, scheme, pw.HashedPassword)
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

	if _, err := tmp.WriteString(b.String()); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Chmod(0644); err != nil {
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
