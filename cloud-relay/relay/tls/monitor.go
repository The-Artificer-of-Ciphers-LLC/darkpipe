// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


// Package tls provides TLS monitoring and strict mode configuration for Postfix.
package tls

import (
	"bufio"
	"context"
	"io"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/darkpipe/darkpipe/cloud-relay/relay/notify"
	"github.com/darkpipe/darkpipe/internal/privacy"
)

// TLSMonitor monitors Postfix logs for TLS connection quality and emits notifications.
type TLSMonitor struct {
	notifier  notify.Notifier
	logReader io.Reader
}

// Postfix log patterns for TLS detection
var (
	// Pattern for successful TLS connections
	tlsSuccessPattern = regexp.MustCompile(`Anonymous TLS connection established`)

	// Pattern for TLS required but not offered (strict mode violation)
	tlsRequiredPattern = regexp.MustCompile(`TLS is required, but was not offered`)

	// Pattern for certificate verification failures
	tlsUntrustedPattern = regexp.MustCompile(`untrusted issuer|certificate verification failed|Untrusted TLS connection`)

	// Pattern for TLS handshake failures
	tlsHandshakeFailPattern = regexp.MustCompile(`Cannot start TLS|TLS handshake failed`)

	// Pattern for opportunistic plaintext fallback or TLS unavailability
	tlsPlaintextFallbackPattern = regexp.MustCompile(`(?i)delivery temporarily suspended.*TLS|falling back to plaintext|retrying without TLS|TLS connection unavailable|does not offer TLS|STARTTLS not supported|plaintext connection`)

	// Pattern to extract email addresses for log redaction
	emailExtractPattern = regexp.MustCompile(`[^<>\s@]+@[^<>\s@]+`)

	// Pattern to extract domain from log lines: to=<user@domain>
	domainExtractPattern = regexp.MustCompile(`to=<[^@]+@([^>]+)>`)

	// Alternative pattern for connection info: connect from domain[ip]
	connectFromPattern = regexp.MustCompile(`connect from ([^\[]+)\[`)
)

// NewTLSMonitor creates a new TLS monitor that reads from the provided log stream.
func NewTLSMonitor(logReader io.Reader, notifier notify.Notifier) *TLSMonitor {
	return &TLSMonitor{
		notifier:  notifier,
		logReader: logReader,
	}
}

// Monitor reads lines from the log stream and detects TLS-related events.
// It blocks until the context is cancelled or the log stream ends.
func (m *TLSMonitor) Monitor(ctx context.Context) error {
	scanner := bufio.NewScanner(m.logReader)
	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}

		if !scanner.Scan() {
			// End of stream or error
			if err := scanner.Err(); err != nil {
				return err
			}
			return nil
		}

		line := scanner.Text()
		m.processLogLine(ctx, line)
	}
}

// processLogLine analyzes a single log line for TLS events.
func (m *TLSMonitor) processLogLine(ctx context.Context, line string) {
	// Successful TLS connection (info only, no notification)
	if tlsSuccessPattern.MatchString(line) {
		log.Printf("INFO: Successful TLS connection detected")
		return
	}

	// TLS required but not offered (strict mode violation)
	if tlsRequiredPattern.MatchString(line) {
		m.sendEvent(ctx, "tls_failure", "TLS is required, but remote server did not offer TLS", line)
		return
	}

	// Certificate verification failures
	if tlsUntrustedPattern.MatchString(line) {
		m.sendEvent(ctx, "tls_warning", "TLS certificate verification failed (untrusted issuer)", line)
		return
	}

	// TLS handshake failures
	if tlsHandshakeFailPattern.MatchString(line) {
		m.sendEvent(ctx, "tls_warning", "TLS handshake failed", line)
		return
	}

	// Opportunistic plaintext fallback or TLS unavailable
	if tlsPlaintextFallbackPattern.MatchString(line) {
		m.sendEvent(ctx, "tls_warning", "Opportunistic TLS fallback to plaintext or TLS unavailable", line)
		return
	}
}

func (m *TLSMonitor) sendEvent(ctx context.Context, eventType, message, line string) {
	if m.notifier == nil {
		return
	}
	event := notify.Event{
		Type:      eventType,
		Domain:    extractDomain(line),
		Message:   message,
		Timestamp: time.Now(),
		Details: map[string]string{
			"log_line": redactLogLine(line),
		},
	}
	if err := m.notifier.Send(ctx, event); err != nil {
		log.Printf("ERROR: Failed to send %s notification: %v", eventType, err)
	}
}

func redactLogLine(line string) string {
	return emailExtractPattern.ReplaceAllStringFunc(line, privacy.RedactEmail)
}

// extractDomain attempts to extract the domain from a Postfix log line.
func extractDomain(line string) string {
	// Try to extract from to=<user@domain>
	if matches := domainExtractPattern.FindStringSubmatch(line); len(matches) > 1 {
		return matches[1]
	}

	// Try to extract from connect from domain[ip]
	if matches := connectFromPattern.FindStringSubmatch(line); len(matches) > 1 {
		return strings.TrimSpace(matches[1])
	}

	// Fallback: return "unknown"
	return "unknown"
}
