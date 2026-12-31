// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package queue

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestEnqueueDequeue(t *testing.T) {
	tempDir := t.TempDir()
	cfg := QueueConfig{
		KeyPath:       filepath.Join(tempDir, "identity"),
		MaxRAMBytes:   10 * 1024 * 1024, // 10MB
		MaxMessages:   100,
		TTLHours:      24,
		SnapshotPath:  filepath.Join(tempDir, "snapshot.json"),
	}

	q, err := NewMessageQueue(cfg)
	if err != nil {
		t.Fatalf("NewMessageQueue() error: %v", err)
	}
	defer q.Close()

	// Enqueue a message
	from := "sender@example.com"
	to := []string{"recipient@example.com"}
	msgData := []byte("Message-ID: <test123@example.com>\r\n\r\nTest body")

	ctx := context.Background()
	if err := q.Enqueue(ctx, from, to, bytes.NewReader(msgData)); err != nil {
		t.Fatalf("Enqueue() error: %v", err)
	}

	// Verify queue length
	if q.Len() != 1 {
		t.Errorf("Queue length = %d, want 1", q.Len())
	}

	// Verify RAM usage
	if q.RAMUsage() == 0 {
		t.Error("RAM usage is 0 after enqueue")
	}

	// Dequeue the message
	msg, plaintext, err := q.Dequeue(ctx, "<test123@example.com>")
	if err != nil {
		t.Fatalf("Dequeue() error: %v", err)
	}

	// Verify message metadata
	if msg.From != from {
		t.Errorf("Message from = %q, want %q", msg.From, from)
	}
	if len(msg.To) != 1 || msg.To[0] != to[0] {
		t.Errorf("Message to = %v, want %v", msg.To, to)
	}

	// Verify plaintext
	if !bytes.Equal(plaintext, msgData) {
		t.Errorf("Decrypted data doesn't match original.\nWant: %q\nGot:  %q", msgData, plaintext)
	}

	// Verify queue is empty
	if q.Len() != 0 {
		t.Errorf("Queue length = %d after dequeue, want 0", q.Len())
	}

	// Verify RAM usage is 0
	if q.RAMUsage() != 0 {
		t.Errorf("RAM usage = %d after dequeue, want 0", q.RAMUsage())
	}
}

func TestDedup(t *testing.T) {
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

	msgData := []byte("Message-ID: <duplicate@example.com>\r\n\r\nTest")
	ctx := context.Background()

	// Enqueue same message twice
	if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader(msgData)); err != nil {
		t.Fatalf("First Enqueue() error: %v", err)
	}

	if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader(msgData)); err != nil {
		t.Fatalf("Second Enqueue() error: %v", err)
	}

	// Should only have one message (deduplicated)
	if q.Len() != 1 {
		t.Errorf("Queue length = %d, want 1 (deduplication failed)", q.Len())
	}
}

func TestFallbackMessageID(t *testing.T) {
	tempDir := t.TempDir()
	snapshotPath := filepath.Join(tempDir, "snapshot.json")
	cfg := QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  100,
		TTLHours:     24,
		SnapshotPath: snapshotPath,
	}

	ctx := context.Background()
	q, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer q.Close()

	// Message without Message-ID header
	msgData := []byte("Subject: Test\r\n\r\nBody without Message-ID")

	if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader(msgData)); err != nil {
		t.Fatalf("Enqueue() error: %v", err)
	}

	// Should have generated fallback ID
	if q.Len() != 1 {
		t.Errorf("Queue length = %d, want 1", q.Len())
	}

	if err := q.Snapshot(); err != nil {
		t.Fatalf("Snapshot() error: %v", err)
	}
	snapBytes, err := os.ReadFile(snapshotPath)
	if err != nil {
		t.Fatalf("ReadFile(snapshot) error: %v", err)
	}
	if !strings.Contains(string(snapBytes), "fallback-") {
		t.Error("Expected fallback Message-ID in queue snapshot")
	}
}

func TestQueueFull(t *testing.T) {
	tempDir := t.TempDir()
	cfg := QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  1024, // 1KB limit (very small)
		MaxMessages:  100,
		TTLHours:     24,
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
	}

	q, err := NewMessageQueue(cfg)
	if err != nil {
		t.Fatalf("NewMessageQueue() error: %v", err)
	}
	defer q.Close()

	ctx := context.Background()

	// Try to enqueue a large message that exceeds RAM limit
	largeMsg := bytes.Repeat([]byte("x"), 2048) // 2KB message
	msgData := append([]byte("Message-ID: <large@example.com>\r\n\r\n"), largeMsg...)

	err = q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader(msgData))
	if err != ErrQueueFull {
		t.Errorf("Enqueue() error = %v, want ErrQueueFull", err)
	}

	// Queue should be empty
	if q.Len() != 0 {
		t.Errorf("Queue length = %d, want 0 (message should not be enqueued)", q.Len())
	}
}

func TestPurgeExpired(t *testing.T) {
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

	// Advance clock by 2 hours
	now = now.Add(2 * time.Hour)

	// Purge expired messages
	purged := q.PurgeExpired(ctx)
	if purged != 1 {
		t.Errorf("PurgeExpired() = %d, want 1", purged)
	}

	// Queue should be empty
	if q.Len() != 0 {
		t.Errorf("Queue length = %d after purge, want 0", q.Len())
	}

	// RAM usage should be 0
	if q.RAMUsage() != 0 {
		t.Errorf("RAM usage = %d after purge, want 0", q.RAMUsage())
	}
}

func TestSnapshot(t *testing.T) {
	tempDir := t.TempDir()
	snapshotPath := filepath.Join(tempDir, "snapshot.json")
	cfg := QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  100,
		TTLHours:     24,
		SnapshotPath: snapshotPath,
	}

	q, err := NewMessageQueue(cfg)
	if err != nil {
		t.Fatalf("NewMessageQueue() error: %v", err)
	}

	// Enqueue a message
	msgData := []byte("Message-ID: <snapshot-test@example.com>\r\n\r\nTest")
	ctx := context.Background()
	if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader(msgData)); err != nil {
		t.Fatalf("Enqueue() error: %v", err)
	}

	// Write snapshot
	if err := q.Snapshot(); err != nil {
		t.Fatalf("Snapshot() error: %v", err)
	}

	// Verify snapshot file exists
	if _, err := os.Stat(snapshotPath); err != nil {
		t.Fatalf("Snapshot file not created: %v", err)
	}

	// Verify snapshot content is valid JSON
	data, err := os.ReadFile(snapshotPath)
	if err != nil {
		t.Fatalf("Read snapshot file error: %v", err)
	}

	if !strings.Contains(string(data), "snapshot-test@example.com") {
		t.Error("Snapshot doesn't contain expected message ID")
	}

	q.Close()
}

func TestQueueRAMTracking(t *testing.T) {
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

	ctx := context.Background()

	// Initial RAM should be 0
	if q.RAMUsage() != 0 {
		t.Errorf("Initial RAM usage = %d, want 0", q.RAMUsage())
	}

	// Enqueue multiple messages
	for i := 0; i < 3; i++ {
		msgData := []byte("Message-ID: <msg" + string(rune('0'+i)) + "@example.com>\r\n\r\nTest")
		if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader(msgData)); err != nil {
			t.Fatalf("Enqueue() message %d error: %v", i, err)
		}
	}

	ramAfterEnqueue := q.RAMUsage()
	if ramAfterEnqueue == 0 {
		t.Error("RAM usage is 0 after enqueuing 3 messages")
	}

	// Dequeue one message
	if _, _, err := q.Dequeue(ctx, "<msg0@example.com>"); err != nil {
		t.Fatalf("Dequeue() error: %v", err)
	}

	ramAfterDequeue := q.RAMUsage()
	if ramAfterDequeue >= ramAfterEnqueue {
		t.Errorf("RAM usage after dequeue (%d) >= before dequeue (%d)", ramAfterDequeue, ramAfterEnqueue)
	}
}

func TestDequeueNotFound(t *testing.T) {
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

	// Try to dequeue non-existent message
	_, _, err = q.Dequeue(context.Background(), "<nonexistent@example.com>")
	if err != ErrNotFound {
		t.Errorf("Dequeue() error = %v, want ErrNotFound", err)
	}
}

func TestQueueMaxMessages(t *testing.T) {
	tempDir := t.TempDir()
	cfg := QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  100 * 1024 * 1024, // High RAM limit
		MaxMessages:  2,                 // Only 2 messages allowed
		TTLHours:     24,
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
	}

	q, err := NewMessageQueue(cfg)
	if err != nil {
		t.Fatalf("NewMessageQueue() error: %v", err)
	}
	defer q.Close()

	ctx := context.Background()

	// Enqueue 2 messages (should succeed)
	for i := 0; i < 2; i++ {
		msgData := []byte("Message-ID: <msg" + string(rune('0'+i)) + "@example.com>\r\n\r\nTest")
		if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader(msgData)); err != nil {
			t.Fatalf("Enqueue() message %d error: %v", i, err)
		}
	}

	// Try to enqueue 3rd message (should fail)
	msgData := []byte("Message-ID: <msg3@example.com>\r\n\r\nTest")
	err = q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader(msgData))
	if err != ErrQueueFull {
		t.Errorf("Enqueue() 3rd message error = %v, want ErrQueueFull", err)
	}
}

type mockObjectStore struct {
	mu          sync.Mutex
	objects     map[string][]byte
	deletedKeys []string
}

func newMockObjectStore() *mockObjectStore {
	return &mockObjectStore{
		objects: make(map[string][]byte),
	}
}

func (m *mockObjectStore) Upload(ctx context.Context, messageID string, data []byte) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := sanitizeMessageIDToKey(messageID)
	cp := make([]byte, len(data))
	copy(cp, data)
	m.objects[key] = cp
	return key, nil
}

func (m *mockObjectStore) Download(ctx context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, ok := m.objects[key]
	if !ok {
		return nil, os.ErrNotExist
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	return cp, nil
}

func (m *mockObjectStore) Delete(ctx context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, key)
	m.deletedKeys = append(m.deletedKeys, key)
	return nil
}

func (m *mockObjectStore) List(ctx context.Context, prefix string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	keys := make([]string, 0, len(m.objects))
	for k := range m.objects {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	return keys, nil
}

func TestSnapshot_CreatesMissingDir(t *testing.T) {
	tempDir := t.TempDir()
	snapshotPath := filepath.Join(tempDir, "nested", "queue-state", "snapshot.json")
	cfg := QueueConfig{
		KeyPath:      filepath.Join(tempDir, "nested", "key", "identity"),
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  100,
		TTLHours:     24,
		SnapshotPath: snapshotPath,
	}

	q, err := NewMessageQueue(cfg)
	if err != nil {
		t.Fatalf("NewMessageQueue() error: %v", err)
	}

	if err := q.Snapshot(); err != nil {
		t.Fatalf("Snapshot() error: %v", err)
	}
	if _, err := os.Stat(snapshotPath); err != nil {
		t.Fatalf("Snapshot file not created: %v", err)
	}
}

func TestPurgeExpired_OverflowAndRAM(t *testing.T) {
	tempDir := t.TempDir()
	store := newMockObjectStore()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	cfg := QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  1, // First message spills to overflow when second is enqueued
		TTLHours:     1,
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
		Overflow:     store,
		Clock:        func() time.Time { return now },
	}

	ctx := context.Background()
	q, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer q.Close()

	overflowPayload := []byte("Message-ID: <overflow-expired@example.com>\r\n\r\nOverflow body")
	if err := q.Enqueue(ctx, "a@example.com", []string{"b@example.com"}, bytes.NewReader(overflowPayload)); err != nil {
		t.Fatalf("Enqueue(overflow) error: %v", err)
	}

	ramMsg := []byte("Message-ID: <ram-expired@example.com>\r\n\r\nRAM body")
	if err := q.Enqueue(ctx, "a@example.com", []string{"b@example.com"}, bytes.NewReader(ramMsg)); err != nil {
		t.Fatalf("Enqueue(ram) error: %v", err)
	}

	ovKey := sanitizeMessageIDToKey("<overflow-expired@example.com>")
	now = now.Add(2 * time.Hour)

	purged := q.PurgeExpired(ctx)
	if purged != 2 {
		t.Fatalf("PurgeExpired() = %d, want 2", purged)
	}
	if q.RAMUsage() != 0 {
		t.Errorf("RAMUsage() = %d, want 0 (must not go negative)", q.RAMUsage())
	}
	if len(store.deletedKeys) != 1 || store.deletedKeys[0] != ovKey {
		t.Errorf("deletedKeys = %v, want [%s]", store.deletedKeys, ovKey)
	}
}

func TestDequeue_CorruptedMessageRemoved(t *testing.T) {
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

	if err := q.Enqueue(ctx, "a@example.com", []string{"b@example.com"}, bytes.NewReader([]byte("Message-ID: <bad@example.com>\r\n\r\nBad"))); err != nil {
		t.Fatalf("Enqueue(bad) error: %v", err)
	}
	if err := q.Enqueue(ctx, "a@example.com", []string{"b@example.com"}, bytes.NewReader([]byte("Message-ID: <good@example.com>\r\n\r\nGood"))); err != nil {
		t.Fatalf("Enqueue(good) error: %v", err)
	}

	// Corrupt the overflowed first message in the ObjectStore
	badKey := sanitizeMessageIDToKey("<bad@example.com>")
	store.mu.Lock()
	store.objects[badKey][len(store.objects[badKey])-1] ^= 0xFF
	store.mu.Unlock()

	_, _, err = q.Dequeue(ctx, "<bad@example.com>")
	if !errors.Is(err, ErrCorruptedMessage) {
		t.Fatalf("Dequeue(bad) error = %v, want ErrCorruptedMessage", err)
	}
	if q.Len() != 1 {
		t.Fatalf("Len() = %d after corrupted Dequeue, want 1", q.Len())
	}

	// Second message should still dequeue cleanly
	msg, plaintext, err := q.Dequeue(ctx, "<good@example.com>")
	if err != nil {
		t.Fatalf("Dequeue(good) error: %v", err)
	}
	if msg.ID != "<good@example.com>" || !strings.Contains(string(plaintext), "Good") {
		t.Errorf("unexpected good message: id=%s body=%q", msg.ID, string(plaintext))
	}
	if q.RAMUsage() != 0 {
		t.Errorf("RAMUsage() = %d, want 0", q.RAMUsage())
	}
}

func TestRestore_OverflowMessages(t *testing.T) {
	tempDir := t.TempDir()
	keyPath := filepath.Join(tempDir, "identity")
	snapshotPath := filepath.Join(tempDir, "snapshot.json")
	store := newMockObjectStore()
	cfg := QueueConfig{
		KeyPath:      keyPath,
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  1,
		TTLHours:     24,
		SnapshotPath: snapshotPath,
		Overflow:     store,
	}

	ctx := context.Background()
	q1, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("Open(1) error: %v", err)
	}

	if err := q1.Enqueue(ctx, "a@example.com", []string{"b@example.com"}, bytes.NewReader([]byte("Message-ID: <ov@example.com>\r\n\r\nOverflowBody"))); err != nil {
		t.Fatalf("Enqueue(ov) error: %v", err)
	}
	if err := q1.Enqueue(ctx, "a@example.com", []string{"b@example.com"}, bytes.NewReader([]byte("Message-ID: <ram@example.com>\r\n\r\nRamBody"))); err != nil {
		t.Fatalf("Enqueue(ram) error: %v", err)
	}

	if err := q1.Close(); err != nil {
		t.Fatalf("q1.Close() error: %v", err)
	}

	// Open automatically restores snapshot + reconciles S3 overflow
	q2, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("Open(2) error: %v", err)
	}
	defer q2.Close()

	if q2.Len() != 1 {
		t.Fatalf("q2.Len() = %d, want 1 (only overflow message)", q2.Len())
	}
	if q2.RAMUsage() != 0 {
		t.Errorf("q2.RAMUsage() = %d, want 0", q2.RAMUsage())
	}

	msg, plaintext, err := q2.Dequeue(ctx, "<ov@example.com>")
	if err != nil {
		t.Fatalf("q2.Dequeue(<ov@example.com>) error: %v", err)
	}
	if msg.ID != "<ov@example.com>" || !strings.Contains(string(plaintext), "OverflowBody") {
		t.Errorf("unexpected restored message: id=%s body=%q", msg.ID, string(plaintext))
	}
}

func TestNewMessageQueue_DefaultMaxRAM(t *testing.T) {
	tempDir := t.TempDir()
	q, err := Open(context.Background(), QueueConfig{
		KeyPath: filepath.Join(tempDir, "identity"),
	})
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer q.Close()

	if err := q.Enqueue(context.Background(), "a@example.com", []string{"b@example.com"}, bytes.NewReader([]byte("Message-ID: <default@example.com>\r\n\r\nBody"))); err != nil {
		t.Fatalf("Enqueue() error: %v", err)
	}
	if q.Len() != 1 || q.RAMUsage() == 0 {
		t.Errorf("unexpected state with default config: len=%d ram=%d", q.Len(), q.RAMUsage())
	}
}

func TestEnqueue_MaxMessagesSpillsToOverflow(t *testing.T) {
	tempDir := t.TempDir()
	store := newMockObjectStore()
	ctx := context.Background()
	q, err := Open(ctx, QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  2,
		TTLHours:     24,
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
		Overflow:     store,
	})
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer q.Close()

	ids := []string{"<m1@example.com>", "<m2@example.com>", "<m3@example.com>", "<m4@example.com>", "<m5@example.com>"}
	for _, id := range ids {
		body := []byte("Message-ID: " + id + "\r\n\r\nBody for " + id)
		if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader(body)); err != nil {
			t.Fatalf("Enqueue(%s) error: %v", id, err)
		}
	}

	if q.Len() != 5 {
		t.Fatalf("Len() = %d, want 5", q.Len())
	}
	if len(store.objects) != 3 {
		t.Fatalf("len(store.objects) = %d, want 3 spilled to S3", len(store.objects))
	}

	for _, id := range ids {
		msg, plaintext, err := q.Dequeue(ctx, id)
		if err != nil {
			t.Fatalf("Dequeue(%s) error: %v", id, err)
		}
		if msg.ID != id || !strings.Contains(string(plaintext), id) {
			t.Errorf("unexpected dequeued message for %s: id=%s", id, msg.ID)
		}
	}
	if q.Len() != 0 || q.RAMUsage() != 0 {
		t.Errorf("queue not empty after draining: len=%d ram=%d", q.Len(), q.RAMUsage())
	}
}

func TestEnqueue_SingleMessageExceedsMaxRAMGoesToOverflow(t *testing.T) {
	tempDir := t.TempDir()
	store := newMockObjectStore()
	ctx := context.Background()
	q, err := Open(ctx, QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  512,
		MaxMessages:  2,
		TTLHours:     24,
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
		Overflow:     store,
	})
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer q.Close()

	largeBody := append([]byte("Message-ID: <oversized@example.com>\r\n\r\n"), bytes.Repeat([]byte("A"), 2048)...)
	if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader(largeBody)); err != nil {
		t.Fatalf("Enqueue(oversized) error: %v", err)
	}

	if q.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", q.Len())
	}
	if q.RAMUsage() != 0 {
		t.Fatalf("expected 0 RAM usage, got ram=%d", q.RAMUsage())
	}
	if len(store.objects) != 1 {
		t.Fatalf("len(store.objects) = %d, want 1", len(store.objects))
	}

	_, plaintext, err := q.Dequeue(ctx, "<oversized@example.com>")
	if err != nil {
		t.Fatalf("Dequeue(oversized) error: %v", err)
	}
	if !bytes.Equal(plaintext, largeBody) {
		t.Errorf("dequeued plaintext mismatch (got %d bytes, want %d)", len(plaintext), len(largeBody))
	}
}

func TestOverflowFormat_DPQ1RoundTripAndLegacyCompat(t *testing.T) {
	tempDir := t.TempDir()
	id, err := LoadOrCreateIdentity(filepath.Join(tempDir, "identity"))
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity() error: %v", err)
	}

	rawEmail := []byte("Message-ID: <dpq1@example.com>\r\n\r\nSecret body")
	encrypted, checksum, err := Encrypt(rawEmail, id.Recipient())
	if err != nil {
		t.Fatalf("Encrypt() error: %v", err)
	}

	msg := &QueuedMessage{
		ID:            "<dpq1@example.com>",
		From:          "alice@example.com",
		To:            []string{"bob@example.com"},
		EnqueuedAt:    time.Now().UTC().Truncate(time.Second),
		EncryptedData: encrypted,
		Checksum:      checksum,
		Size:          int64(len(encrypted)),
	}

	packed, err := packOverflowObject(msg, id.Recipient())
	if err != nil {
		t.Fatalf("packOverflowObject() error: %v", err)
	}
	if string(packed[:4]) != "DPQ1" {
		t.Fatalf("magic = %q, want DPQ1", string(packed[:4]))
	}
	if bytes.Contains(packed, []byte("alice@example.com")) || bytes.Contains(packed, []byte("bob@example.com")) || bytes.Contains(packed, []byte("dpq1@example.com")) {
		t.Fatal("packed DPQ1 object contains plaintext PII or message ID")
	}

	meta, body, isDPQ1, err := unpackOverflowObject(packed, id)
	if err != nil {
		t.Fatalf("unpackOverflowObject(DPQ1) error: %v", err)
	}
	if !isDPQ1 || meta == nil {
		t.Fatal("expected isDPQ1=true and non-nil metadata")
	}
	if meta.ID != msg.ID || meta.From != msg.From || meta.Checksum != msg.Checksum || meta.Size != msg.Size {
		t.Errorf("metadata mismatch: got %+v, want ID=%s From=%s", meta, msg.ID, msg.From)
	}
	plaintext, err := Decrypt(body, meta.Checksum, id)
	if err != nil {
		t.Fatalf("Decrypt(DPQ1 body) error: %v", err)
	}
	if !bytes.Equal(plaintext, rawEmail) {
		t.Errorf("plaintext mismatch: got %q, want %q", plaintext, rawEmail)
	}

	// Legacy raw age object without DPQ1 magic
	legacyMeta, legacyBody, legacyIsDPQ1, err := unpackOverflowObject(encrypted, id)
	if err != nil {
		t.Fatalf("unpackOverflowObject(legacy) error: %v", err)
	}
	if legacyIsDPQ1 || legacyMeta != nil {
		t.Fatal("expected isDPQ1=false and nil metadata for legacy object")
	}
	legacyPlain, err := Decrypt(legacyBody, checksum, id)
	if err != nil {
		t.Fatalf("Decrypt(legacy) error: %v", err)
	}
	if !bytes.Equal(legacyPlain, rawEmail) {
		t.Errorf("legacy plaintext mismatch")
	}
}

func TestRestoreContext_DropsStaleSnapshotEntriesAndDoesNotTruncate(t *testing.T) {
	tempDir := t.TempDir()
	store := newMockObjectStore()
	cfg := QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  2,
		TTLHours:     24,
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
		Overflow:     store,
	}

	q1, err := NewMessageQueue(cfg)
	if err != nil {
		t.Fatalf("NewMessageQueue(1) error: %v", err)
	}

	ctx := context.Background()
	// Enqueue 6 messages with MaxMessages=2 -> 4 spilled to S3, 2 in RAM
	for i := 1; i <= 6; i++ {
		id := "<m" + string(rune('0'+i)) + "@example.com>"
		body := []byte("Message-ID: " + id + "\r\n\r\nBody")
		if err := q1.Enqueue(ctx, "a@example.com", []string{"b@example.com"}, bytes.NewReader(body)); err != nil {
			t.Fatalf("Enqueue(%s) error: %v", id, err)
		}
	}
	if err := q1.Snapshot(); err != nil {
		t.Fatalf("q1.Snapshot() error: %v", err)
	}

	// Delete m1 from S3 directly (simulating prior delivery before crash, leaving stale snapshot)
	staleKey := sanitizeMessageIDToKey("<m1@example.com>")
	if err := store.Delete(ctx, staleKey); err != nil {
		t.Fatalf("store.Delete() error: %v", err)
	}

	// Open automatically restores snapshot + reconciles S3 -> should recover m2, m3, m4 (3 > MaxMessages=2) and drop stale m1
	q2, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("Open(2) error: %v", err)
	}
	defer q2.Close()

	if q2.Len() != 3 {
		t.Fatalf("q2.Len() = %d, want 3 (stale m1 dropped, remaining 3 not truncated at MaxMessages=2)", q2.Len())
	}
	if q2.RAMUsage() != 0 {
		t.Errorf("q2.RAMUsage() = %d, want 0", q2.RAMUsage())
	}
}

func TestDequeue_MissingOverflowObjectRemovesAndReturnsErrOverflowNotFound(t *testing.T) {
	tempDir := t.TempDir()
	store := newMockObjectStore()
	q, err := NewMessageQueue(QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  1,
		TTLHours:     24,
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
		Overflow:     store,
	})
	if err != nil {
		t.Fatalf("NewMessageQueue() error: %v", err)
	}
	defer q.Close()

	ctx := context.Background()
	if err := q.Enqueue(ctx, "a@example.com", []string{"b@example.com"}, bytes.NewReader([]byte("Message-ID: <gone@example.com>\r\n\r\nGone"))); err != nil {
		t.Fatalf("Enqueue(1) error: %v", err)
	}
	if err := q.Enqueue(ctx, "a@example.com", []string{"b@example.com"}, bytes.NewReader([]byte("Message-ID: <keep@example.com>\r\n\r\nKeep"))); err != nil {
		t.Fatalf("Enqueue(2) error: %v", err)
	}

	// Delete <gone@example.com> from S3
	_ = store.Delete(ctx, sanitizeMessageIDToKey("<gone@example.com>"))

	_, _, err = q.Dequeue(ctx, "<gone@example.com>")
	if !errors.Is(err, ErrOverflowNotFound) {
		t.Fatalf("Dequeue() error = %v, want ErrOverflowNotFound", err)
	}
	if q.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", q.Len())
	}
}

func TestProcessQueue_SkipsMissingOverflowObject(t *testing.T) {
	tempDir := t.TempDir()
	store := newMockObjectStore()
	q, err := NewMessageQueue(QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  1,
		TTLHours:     24,
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
		Overflow:     store,
	})
	if err != nil {
		t.Fatalf("NewMessageQueue() error: %v", err)
	}
	defer q.Close()

	ctx := context.Background()
	if err := q.Enqueue(ctx, "a@example.com", []string{"b@example.com"}, bytes.NewReader([]byte("Message-ID: <missing-head@example.com>\r\n\r\nMissing"))); err != nil {
		t.Fatalf("Enqueue(1) error: %v", err)
	}
	if err := q.Enqueue(ctx, "a@example.com", []string{"b@example.com"}, bytes.NewReader([]byte("Message-ID: <healthy-next@example.com>\r\n\r\nHealthy"))); err != nil {
		t.Fatalf("Enqueue(2) error: %v", err)
	}

	_ = store.Delete(ctx, sanitizeMessageIDToKey("<missing-head@example.com>"))

	mock := &mockDeliver{}
	q.processQueue(ctx, mock.deliver)

	if mock.getCallCount() != 1 {
		t.Errorf("Forward called %d times, want 1 (healthy-next should be delivered)", mock.getCallCount())
	}
	if q.Len() != 0 {
		t.Errorf("Len() = %d, want 0", q.Len())
	}
}

func TestRestoreContext_RecoversOrphanedDPQ1ObjectsAndCleansExpiredOrCorrupted(t *testing.T) {
	tempDir := t.TempDir()
	keyPath := filepath.Join(tempDir, "identity")
	snapshotPath := filepath.Join(tempDir, "snapshot.json")
	store := newMockObjectStore()

	id, err := LoadOrCreateIdentity(keyPath)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity() error: %v", err)
	}

	ctx := context.Background()
	now := time.Now().UTC()

	// Helper to upload a DPQ1 object directly to S3 without any snapshot
	uploadDPQ1 := func(msgID string, enqueuedAt time.Time) string {
		raw := []byte("Message-ID: " + msgID + "\r\n\r\nBody " + msgID)
		enc, csum, err := Encrypt(raw, id.Recipient())
		if err != nil {
			t.Fatalf("Encrypt(%s) error: %v", msgID, err)
		}
		m := &QueuedMessage{
			ID:            msgID,
			From:          "sender@example.com",
			To:            []string{"rcpt@example.com"},
			EnqueuedAt:    enqueuedAt,
			EncryptedData: enc,
			Checksum:      csum,
			Size:          int64(len(enc)),
		}
		blob, err := packOverflowObject(m, id.Recipient())
		if err != nil {
			t.Fatalf("packOverflowObject(%s) error: %v", msgID, err)
		}
		key, err := store.Upload(ctx, msgID, blob)
		if err != nil {
			t.Fatalf("store.Upload(%s) error: %v", msgID, err)
		}
		return key
	}

	// Upload newer first, older second, plus expired and corrupted orphans
	_ = uploadDPQ1("<orphan-newer@example.com>", now.Add(-5*time.Minute))
	_ = uploadDPQ1("<orphan-older@example.com>", now.Add(-10*time.Minute))
	expiredKey := uploadDPQ1("<orphan-expired@example.com>", now.Add(-2*time.Hour))
	corruptKey, err := store.Upload(ctx, "<orphan-corrupt@example.com>", []byte("DPQ1\x00\x00\x00\x04bad!"))
	if err != nil {
		t.Fatalf("store.Upload(corrupt) error: %v", err)
	}

	// No snapshot.json exists (unclean crash); Open automatically restores & reconciles
	q, err := Open(ctx, QueueConfig{
		KeyPath:      keyPath,
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  100,
		TTLHours:     1,
		SnapshotPath: snapshotPath,
		Overflow:     store,
		Clock:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer q.Close()

	// Should recover the 2 valid orphans in FIFO order (older first)
	if q.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", q.Len())
	}

	// Expired and corrupted orphans should be deleted from S3
	if _, ok := store.objects[expiredKey]; ok {
		t.Errorf("expired orphan %s was not deleted from S3", expiredKey)
	}
	if _, ok := store.objects[corruptKey]; ok {
		t.Errorf("corrupted orphan %s was not deleted from S3", corruptKey)
	}

	// Snapshot should be persisted after reconciliation
	if _, err := os.Stat(snapshotPath); err != nil {
		t.Errorf("expected reconciled snapshot.json to be written: %v", err)
	}

	// Deliver both recovered orphans and verify FIFO order (older first)
	var deliveredOrder []string
	q.processQueue(ctx, func(ctx context.Context, from string, to []string, body []byte) error {
		id, err := extractMessageID(body)
		if err != nil {
			return err
		}
		deliveredOrder = append(deliveredOrder, id)
		return nil
	})
	if len(deliveredOrder) != 2 || deliveredOrder[0] != "<orphan-older@example.com>" || deliveredOrder[1] != "<orphan-newer@example.com>" {
		t.Errorf("delivered FIFO order = %v, want [<orphan-older@example.com> <orphan-newer@example.com>]", deliveredOrder)
	}
	if q.Len() != 0 {
		t.Errorf("Len() = %d after delivery, want 0", q.Len())
	}
}
