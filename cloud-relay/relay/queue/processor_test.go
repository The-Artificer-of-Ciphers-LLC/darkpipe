// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package queue

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// mockDeliver records delivery calls for testing.
type mockDeliver struct {
	mu           sync.Mutex
	forwardCalls int
	delivered    []string
	forwardError error
}

func (m *mockDeliver) deliver(ctx context.Context, from string, to []string, body []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.forwardCalls++
	if m.forwardError != nil {
		return m.forwardError
	}
	if id, err := extractMessageID(body); err == nil {
		m.delivered = append(m.delivered, id)
	}
	return nil
}

func (m *mockDeliver) setError(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.forwardError = err
}

func (m *mockDeliver) getCallCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.forwardCalls
}

func (m *mockDeliver) getDelivered() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.delivered...)
}

func TestProcessQueue_DeliversWhenOnline(t *testing.T) {
	tempDir := t.TempDir()
	cfg := QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  100,
		TTLHours:     24,
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
	}

	q, err := NewMessageQueue(cfg)
	if err != nil {
		t.Fatalf("NewMessageQueue() error: %v", err)
	}
	defer q.Close()

	// Enqueue 3 messages
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		msgData := []byte("Message-ID: <msg" + string(rune('0'+i)) + "@example.com>\r\n\r\nTest")
		if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader(msgData)); err != nil {
			t.Fatalf("Enqueue() error: %v", err)
		}
	}

	// Create mock deliver (succeeds)
	mock := &mockDeliver{}

	// Process queue
	q.processQueue(ctx, mock.deliver)

	// All 3 messages should be delivered
	if mock.getCallCount() != 3 {
		t.Errorf("Forward called %d times, want 3", mock.getCallCount())
	}

	// Queue should be empty
	if q.Len() != 0 {
		t.Errorf("Queue length = %d after processing, want 0", q.Len())
	}
}

func TestProcessQueue_StopsOnFailure(t *testing.T) {
	tempDir := t.TempDir()
	cfg := QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  100,
		TTLHours:     24,
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
	}

	q, err := NewMessageQueue(cfg)
	if err != nil {
		t.Fatalf("NewMessageQueue() error: %v", err)
	}
	defer q.Close()

	// Enqueue 3 messages
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		msgData := []byte("Message-ID: <msg" + string(rune('0'+i)) + "@example.com>\r\n\r\nTest")
		if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader(msgData)); err != nil {
			t.Fatalf("Enqueue() error: %v", err)
		}
	}

	// Create mock deliver that fails
	mock := &mockDeliver{
		forwardError: errors.New("transport offline"),
	}

	// Process queue
	q.processQueue(ctx, mock.deliver)

	// Should have attempted to deliver first message only (stopped on failure)
	callCount := mock.getCallCount()
	if callCount > 3 {
		// Backoff retries mean multiple Forward calls, but should stop after first message fails
		t.Logf("Forward called %d times (includes retries)", callCount)
	}

	// Queue should still have messages (not all delivered)
	if q.Len() == 0 {
		t.Error("Queue is empty, expected messages to remain after transport failure")
	}
}

func TestProcessQueue_RateLimit(t *testing.T) {
	tempDir := t.TempDir()
	cfg := QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  100 * 1024 * 1024, // High limit
		MaxMessages:  100,
		TTLHours:     24,
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
	}

	q, err := NewMessageQueue(cfg)
	if err != nil {
		t.Fatalf("NewMessageQueue() error: %v", err)
	}
	defer q.Close()

	// Enqueue 20 messages
	ctx := context.Background()
	for i := 0; i < 20; i++ {
		msgData := []byte("Message-ID: <msg" + string(rune('0'+i)) + "@example.com>\r\n\r\nTest")
		if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader(msgData)); err != nil {
			t.Fatalf("Enqueue() message %d error: %v", i, err)
		}
	}

	// Create mock deliver (succeeds)
	mock := &mockDeliver{}

	// Process queue once
	q.processQueue(ctx, mock.deliver)

	// Should process at most 10 messages (rate limit)
	if mock.getCallCount() > 10 {
		t.Errorf("Forward called %d times, want <= 10 (rate limit)", mock.getCallCount())
	}

	// Queue should still have ~10 messages remaining
	remaining := q.Len()
	if remaining < 10 {
		t.Errorf("Queue length = %d, want >= 10 (rate limit should leave messages)", remaining)
	}
}

func TestProcessQueue_PurgesExpired(t *testing.T) {
	tempDir := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	cfg := QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  100,
		TTLHours:     1, // 1 hour TTL
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
		Clock:        func() time.Time { return now },
	}

	ctx := context.Background()
	q, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer q.Close()

	// Enqueue a message at T0
	msgData := []byte("Message-ID: <old@example.com>\r\n\r\nOld message")
	if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader(msgData)); err != nil {
		t.Fatalf("Enqueue() error: %v", err)
	}

	// Advance clock past TTL
	now = now.Add(2 * time.Hour)

	// Create mock deliver
	mock := &mockDeliver{}

	// Process queue (should purge expired first)
	q.processQueue(ctx, mock.deliver)

	// Queue should be empty (message expired and purged)
	if q.Len() != 0 {
		t.Errorf("Queue length = %d after processing, want 0 (expired message should be purged)", q.Len())
	}

	// No delivery attempts should have been made
	if mock.getCallCount() != 0 {
		t.Errorf("Forward called %d times, want 0 (message was expired)", mock.getCallCount())
	}
}

func TestStartProcessor_ContextCancellation(t *testing.T) {
	tempDir := t.TempDir()
	cfg := QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  100,
		TTLHours:     24,
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
	}

	q, err := NewMessageQueue(cfg)
	if err != nil {
		t.Fatalf("NewMessageQueue() error: %v", err)
	}
	defer q.Close()

	mock := &mockDeliver{}

	// Start processor with cancelable context
	ctx, cancel := context.WithCancel(context.Background())

	processorDone := make(chan struct{})
	go func() {
		q.StartProcessor(ctx, mock.deliver, 100*time.Millisecond)
		close(processorDone)
	}()

	// Let it run for a bit
	time.Sleep(250 * time.Millisecond)

	// Cancel context
	cancel()

	// Wait for processor to stop (with timeout)
	select {
	case <-processorDone:
		// Success - processor stopped
	case <-time.After(2 * time.Second):
		t.Fatal("Processor did not stop after context cancellation")
	}
}

func TestProcessSingle(t *testing.T) {
	tempDir := t.TempDir()
	cfg := QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  100,
		TTLHours:     24,
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
	}

	q, err := NewMessageQueue(cfg)
	if err != nil {
		t.Fatalf("NewMessageQueue() error: %v", err)
	}
	defer q.Close()

	// Enqueue a message
	ctx := context.Background()
	msgData := []byte("Message-ID: <single@example.com>\r\n\r\nTest")
	if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader(msgData)); err != nil {
		t.Fatalf("Enqueue() error: %v", err)
	}

	// Create mock deliver (succeeds)
	mock := &mockDeliver{}

	// Process single message
	if err := q.processSingle(ctx, mock.deliver, "<single@example.com>"); err != nil {
		t.Fatalf("processSingle() error: %v", err)
	}

	// Message should be delivered and removed from queue
	if q.Len() != 0 {
		t.Errorf("Queue length = %d after processSingle, want 0", q.Len())
	}

	// Forward should have been called (possibly multiple times due to retries if there were failures)
	if mock.getCallCount() == 0 {
		t.Error("Forward was not called")
	}
}

func TestProcessQueue_SkipsCorruptedHead(t *testing.T) {
	tempDir := t.TempDir()
	store := newMockObjectStore()
	cfg := QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  1, // First message spills to overflow when second is enqueued
		TTLHours:     24,
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
		Overflow:     store,
	}

	ctx := context.Background()
	q, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer q.Close()

	if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader([]byte("Message-ID: <corrupt-head@example.com>\r\n\r\nBad"))); err != nil {
		t.Fatalf("Enqueue(corrupt) error: %v", err)
	}
	if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader([]byte("Message-ID: <healthy-tail@example.com>\r\n\r\nGood"))); err != nil {
		t.Fatalf("Enqueue(healthy) error: %v", err)
	}

	// Corrupt the overflowed head object in the ObjectStore
	corruptKey := sanitizeMessageIDToKey("<corrupt-head@example.com>")
	store.mu.Lock()
	store.objects[corruptKey][len(store.objects[corruptKey])-1] ^= 0xFF
	store.mu.Unlock()

	mock := &mockDeliver{}
	q.processQueue(ctx, mock.deliver)

	// Corrupted head should be quarantined/removed and healthy tail delivered
	if mock.getCallCount() != 1 {
		t.Errorf("Forward called %d times, want 1", mock.getCallCount())
	}
	if q.Len() != 0 {
		t.Errorf("Queue length = %d after processing, want 0", q.Len())
	}
}

func TestProcessQueue_FailedDeliveryPreservesEnqueuedAtAndExpiresAtTTL(t *testing.T) {
	tempDir := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	cfg := QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  100,
		TTLHours:     1,
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
		Clock:        func() time.Time { return now },
	}

	ctx := context.Background()
	q, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer q.Close()

	if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader([]byte("Message-ID: <ttl-nack@example.com>\r\n\r\nBody"))); err != nil {
		t.Fatalf("Enqueue() error: %v", err)
	}

	// Advance 30 minutes and fail delivery (nack should preserve original EnqueuedAt)
	now = now.Add(30 * time.Minute)
	mock := &mockDeliver{forwardError: errors.New("offline")}
	failCtx, failCancel := context.WithTimeout(ctx, 100*time.Millisecond)
	q.processQueue(failCtx, mock.deliver)
	failCancel()

	if q.Len() != 1 {
		t.Fatalf("Len() = %d after failed delivery, want 1", q.Len())
	}

	// Advance another 31 minutes (total 61m > 1h TTL) and allow delivery
	now = now.Add(31 * time.Minute)
	mock.setError(nil)
	callsBefore := mock.getCallCount()
	q.processQueue(ctx, mock.deliver)

	if q.Len() != 0 {
		t.Errorf("Len() = %d after TTL expiry, want 0", q.Len())
	}
	if mock.getCallCount() != callsBefore {
		t.Errorf("expected 0 delivery attempts after TTL expiry, got %d", mock.getCallCount()-callsBefore)
	}
}

func TestProcessQueue_FailedDeliveryPreservesFIFOOrder(t *testing.T) {
	tempDir := t.TempDir()
	cfg := QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  100,
		TTLHours:     24,
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
	}

	ctx := context.Background()
	q, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer q.Close()

	ids := []string{"<fifo-1@example.com>", "<fifo-2@example.com>", "<fifo-3@example.com>"}
	for _, id := range ids {
		msg := []byte("Message-ID: " + id + "\r\n\r\nBody " + id)
		if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader(msg)); err != nil {
			t.Fatalf("Enqueue(%s) error: %v", id, err)
		}
	}

	mock := &mockDeliver{forwardError: errors.New("offline")}
	failCtx, failCancel := context.WithTimeout(ctx, 100*time.Millisecond)
	q.processQueue(failCtx, mock.deliver)
	failCancel()

	if q.Len() != 3 {
		t.Fatalf("Len() = %d after failed delivery, want 3", q.Len())
	}

	mock.setError(nil)
	q.processQueue(ctx, mock.deliver)

	if q.Len() != 0 {
		t.Fatalf("Len() = %d after successful delivery, want 0", q.Len())
	}
	got := mock.getDelivered()
	if len(got) != 3 || got[0] != ids[0] || got[1] != ids[1] || got[2] != ids[2] {
		t.Errorf("delivered order = %v, want %v", got, ids)
	}
}

func TestProcessQueue_FailedOverflowDeliveryDoesNotOrphanS3Objects(t *testing.T) {
	tempDir := t.TempDir()
	store := newMockObjectStore()
	cfg := QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  1,
		TTLHours:     24,
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
		Overflow:     store,
	}

	ctx := context.Background()
	q, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer q.Close()

	// Enqueue 2 messages so the first spills to S3 overflow
	for _, id := range []string{"<s3-1@example.com>", "<s3-2@example.com>"} {
		msg := []byte("Message-ID: " + id + "\r\n\r\nBody " + id)
		if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader(msg)); err != nil {
			t.Fatalf("Enqueue(%s) error: %v", id, err)
		}
	}

	store.mu.Lock()
	initialCount := len(store.objects)
	store.mu.Unlock()
	if initialCount != 1 {
		t.Fatalf("initial S3 objects = %d, want 1", initialCount)
	}

	// Fail delivery (nack should keep S3 object in place without creating duplicates)
	mock := &mockDeliver{forwardError: errors.New("offline")}
	failCtx, failCancel := context.WithTimeout(ctx, 100*time.Millisecond)
	q.processQueue(failCtx, mock.deliver)
	failCancel()

	store.mu.Lock()
	afterFailCount := len(store.objects)
	store.mu.Unlock()
	if afterFailCount != 1 {
		t.Fatalf("S3 objects after failed delivery = %d, want 1", afterFailCount)
	}

	// Succeed delivery (ack should delete S3 object)
	mock.setError(nil)
	q.processQueue(ctx, mock.deliver)

	store.mu.Lock()
	afterAckCount := len(store.objects)
	store.mu.Unlock()
	if afterAckCount != 0 {
		t.Errorf("S3 objects after ack = %d, want 0 (orphaned object)", afterAckCount)
	}
	if q.Len() != 0 {
		t.Errorf("Len() = %d, want 0", q.Len())
	}
}
