// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestWebhookNotifier_RateLimiting(t *testing.T) {
	var mu sync.Mutex
	var received []Event
	statusCode := http.StatusOK

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var ev Event
		_ = json.Unmarshal(body, &ev)
		mu.Lock()
		code := statusCode
		if code >= 200 && code < 300 {
			received = append(received, ev)
		}
		mu.Unlock()
		w.WriteHeader(code)
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	webhook := NewWebhookNotifierWithConfig(WebhookConfig{
		URL:          srv.URL,
		HTTPClient:   srv.Client(),
		Clock:        func() time.Time { return now },
		DedupeWindow: 100 * time.Millisecond,
	})

	ctx := context.Background()
	warnEvent := Event{
		Type:      "tls_warning",
		Domain:    "spam.example.com",
		Message:   "Repeated warning",
		Timestamp: now,
	}

	// Non-2xx response must NOT record rate limit
	mu.Lock()
	statusCode = http.StatusInternalServerError
	mu.Unlock()
	if err := webhook.Send(ctx, warnEvent); err == nil {
		t.Fatal("expected error for 500 response")
	}

	// Retry immediately with 200 OK must NOT be suppressed
	mu.Lock()
	statusCode = http.StatusOK
	mu.Unlock()
	if err := webhook.Send(ctx, warnEvent); err != nil {
		t.Fatalf("expected 200 send to succeed after failed attempt, got %v", err)
	}

	// Immediate second send for same (EventType, Domain) is suppressed
	if err := webhook.Send(ctx, warnEvent); err != nil {
		t.Fatalf("expected no error from rate-limited send, got %v", err)
	}

	// Different EventType for same Domain is NOT suppressed
	failEvent := Event{
		Type:      "tls_failure",
		Domain:    "spam.example.com",
		Message:   "Failure",
		Timestamp: now,
	}
	if err := webhook.Send(ctx, failEvent); err != nil {
		t.Fatalf("expected different event type to succeed, got %v", err)
	}

	// Advance fake clock past dedupeWindow -> same (EventType, Domain) is allowed again
	now = now.Add(150 * time.Millisecond)
	if err := webhook.Send(ctx, warnEvent); err != nil {
		t.Fatalf("expected send after dedupe window to succeed, got %v", err)
	}

	mu.Lock()
	gotCount := len(received)
	mu.Unlock()
	if gotCount != 3 {
		t.Errorf("received %d webhook deliveries, want 3", gotCount)
	}
}
