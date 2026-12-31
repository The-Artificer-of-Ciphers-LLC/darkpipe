// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


// Package notify provides a notification system for TLS events and warnings.
package notify

import (
	"context"
	"time"
)

// Event represents a notification event from the relay system.
type Event struct {
	Type      string            // "tls_warning", "tls_failure"
	Domain    string            // Remote server domain that triggered the event
	Message   string            // Human-readable description
	Timestamp time.Time         // When the event occurred
	Details   map[string]string // Additional metadata (IP, port, TLS version, etc.)
}

// Notifier is the interface for notification backends.
type Notifier interface {
	// Send sends an event notification.
	Send(ctx context.Context, event Event) error
	// Close closes the notifier and releases resources.
	Close() error
}
