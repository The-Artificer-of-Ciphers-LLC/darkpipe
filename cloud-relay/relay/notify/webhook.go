// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


// Package notify provides a notification system for TLS events and warnings.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

type rateLimitKey struct {
	eventType string
	domain    string
}

// WebhookNotifier sends notification events to a webhook endpoint via HTTP POST.
type WebhookNotifier struct {
	url          string
	httpClient   *http.Client
	clock        func() time.Time
	mu           sync.Mutex
	lastNotified map[rateLimitKey]time.Time
	dedupeWindow time.Duration
}

// WebhookConfig holds optional dependencies for WebhookNotifier.
type WebhookConfig struct {
	URL          string
	HTTPClient   *http.Client
	Clock        func() time.Time
	DedupeWindow time.Duration
}

// NewWebhookNotifier creates a new webhook notifier with the specified URL.
func NewWebhookNotifier(url string) *WebhookNotifier {
	return NewWebhookNotifierWithConfig(WebhookConfig{URL: url})
}

// NewWebhookNotifierWithConfig creates a webhook notifier with injected HTTP client, clock, and dedupe window.
func NewWebhookNotifierWithConfig(cfg WebhookConfig) *WebhookNotifier {
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	clock := cfg.Clock
	if clock == nil {
		clock = time.Now
	}
	window := cfg.DedupeWindow
	if window <= 0 {
		window = 1 * time.Hour
	}
	return &WebhookNotifier{
		url:          cfg.URL,
		httpClient:   client,
		clock:        clock,
		lastNotified: make(map[rateLimitKey]time.Time),
		dedupeWindow: window,
	}
}

// Send sends the event as JSON to the webhook URL.
// Rate limits notifications per (EventType, Domain) after a 2xx HTTP response succeeds.
func (w *WebhookNotifier) Send(ctx context.Context, event Event) error {
	key := rateLimitKey{eventType: event.Type, domain: event.Domain}

	w.mu.Lock()
	lastTime, ok := w.lastNotified[key]
	now := w.clock()
	w.mu.Unlock()
	if ok && now.Sub(lastTime) < w.dedupeWindow {
		// Notification suppressed due to rate limiting
		return nil
	}

	// Marshal event to JSON
	payload, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("failed to marshal event: %w", err)
	}

	// Create HTTP request
	req, err := http.NewRequestWithContext(ctx, "POST", w.url, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-DarkPipe-Event", event.Type)

	// Send request (best-effort, do not block mail flow on failure)
	resp, err := w.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("webhook request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned status %d", resp.StatusCode)
	}

	// Record last notification time only after a 2xx HTTP response succeeds
	w.mu.Lock()
	w.lastNotified[key] = w.clock()
	w.mu.Unlock()

	return nil
}

// Close closes the webhook notifier and releases resources.
func (w *WebhookNotifier) Close() error {
	// HTTP client does not require explicit cleanup
	return nil
}
