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

	// Message without Message-ID header
	msgData := []byte("Subject: Test\r\n\r\nBody without Message-ID")
	ctx := context.Background()

	if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader(msgData)); err != nil {
		t.Fatalf("Enqueue() error: %v", err)
	}

	// Should have generated fallback ID
	if q.Len() != 1 {
		t.Errorf("Queue length = %d, want 1", q.Len())
	}

	// Check that the message ID is a fallback (contains "fallback-")
	q.mu.RLock()
	foundFallback := false
	for id := range q.messages {
		if bytes.Contains([]byte(id), []byte("fallback-")) {
			foundFallback = true
			break
		}
	}
	q.mu.RUnlock()

	if !foundFallback {
		t.Error("Expected fallback Message-ID to be generated")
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
	cfg := QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  100,
		TTLHours:     1, // 1 hour TTL
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
	}

	q, err := NewMessageQueue(cfg)
	if err != nil {
		t.Fatalf("NewMessageQueue() error: %v", err)
	}
	defer q.Close()

	ctx := context.Background()

	// Enqueue a message
	msgData := []byte("Message-ID: <old@example.com>\r\n\r\nOld message")
	if err := q.Enqueue(ctx, "sender@example.com", []string{"rcpt@example.com"}, bytes.NewReader(msgData)); err != nil {
		t.Fatalf("Enqueue() error: %v", err)
	}

	// Manually set the message's enqueue time to 2 hours ago
	q.mu.Lock()
	for _, msg := range q.messages {
		msg.EnqueuedAt = time.Now().Add(-2 * time.Hour)
	}
	q.mu.Unlock()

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
	q.mu.RLock()
	var firstID string
	if len(q.order) > 0 {
		firstID = q.order[0]
	}
	q.mu.RUnlock()

	if _, _, err := q.Dequeue(ctx, firstID); err != nil {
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
	cfg := QueueConfig{
		KeyPath:      filepath.Join(tempDir, "identity"),
		MaxRAMBytes:  10 * 1024 * 1024,
		MaxMessages:  100,
		TTLHours:     1,
		SnapshotPath: filepath.Join(tempDir, "snapshot.json"),
		Overflow:     store,
	}

	q, err := NewMessageQueue(cfg)
	if err != nil {
		t.Fatalf("NewMessageQueue() error: %v", err)
	}

	ctx := context.Background()
	ramMsg := []byte("Message-ID: <ram-expired@example.com>\r\n\r\nRAM body")
	if err := q.Enqueue(ctx, "a@example.com", []string{"b@example.com"}, bytes.NewReader(ramMsg)); err != nil {
		t.Fatalf("Enqueue(ram) error: %v", err)
	}

	overflowPayload := []byte("Message-ID: <overflow-expired@example.com>\r\n\r\nOverflow body")
	if err := q.Enqueue(ctx, "a@example.com", []string{"b@example.com"}, bytes.NewReader(overflowPayload)); err != nil {
		t.Fatalf("Enqueue(overflow) error: %v", err)
	}

	// Move second message to overflow and backdate both
	q.mu.Lock()
	ovMsg := q.messages["<overflow-expired@example.com>"]
	ovKey, err := store.Upload(ctx, ovMsg.ID, ovMsg.EncryptedData)
	if err != nil {
		q.mu.Unlock()
		t.Fatalf("store.Upload() error: %v", err)
	}
	ovMsg.InOverflow = true
	ovMsg.OverflowKey = ovKey
	ovMsg.EncryptedData = nil
	q.currentRAMBytes -= ovMsg.Size

	expiredAt := time.Now().Add(-2 * time.Hour)
	for _, m := range q.messages {
		m.EnqueuedAt = expiredAt
	}
	q.mu.Unlock()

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

	ctx := context.Background()
	if err := q.Enqueue(ctx, "a@example.com", []string{"b@example.com"}, bytes.NewReader([]byte("Message-ID: <bad@example.com>\r\n\r\nBad"))); err != nil {
		t.Fatalf("Enqueue(bad) error: %v", err)
	}
	if err := q.Enqueue(ctx, "a@example.com", []string{"b@example.com"}, bytes.NewReader([]byte("Message-ID: <good@example.com>\r\n\r\nGood"))); err != nil {
		t.Fatalf("Enqueue(good) error: %v", err)
	}

	// Corrupt the first message
	q.mu.Lock()
	q.messages["<bad@example.com>"].EncryptedData[0] ^= 0xFF
	q.mu.Unlock()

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
		MaxMessages:  100,
		TTLHours:     24,
		SnapshotPath: snapshotPath,
		Overflow:     store,
	}

	q1, err := NewMessageQueue(cfg)
	if err != nil {
		t.Fatalf("NewMessageQueue(1) error: %v", err)
	}

	ctx := context.Background()
	if err := q1.Enqueue(ctx, "a@example.com", []string{"b@example.com"}, bytes.NewReader([]byte("Message-ID: <ov@example.com>\r\n\r\nOverflowBody"))); err != nil {
		t.Fatalf("Enqueue(ov) error: %v", err)
	}
	if err := q1.Enqueue(ctx, "a@example.com", []string{"b@example.com"}, bytes.NewReader([]byte("Message-ID: <ram@example.com>\r\n\r\nRamBody"))); err != nil {
		t.Fatalf("Enqueue(ram) error: %v", err)
	}

	q1.mu.Lock()
	ovMsg := q1.messages["<ov@example.com>"]
	ovKey, err := store.Upload(ctx, ovMsg.ID, ovMsg.EncryptedData)
	if err != nil {
		q1.mu.Unlock()
		t.Fatalf("store.Upload() error: %v", err)
	}
	ovMsg.InOverflow = true
	ovMsg.OverflowKey = ovKey
	ovMsg.EncryptedData = nil
	q1.currentRAMBytes -= ovMsg.Size
	q1.mu.Unlock()

	if err := q1.Close(); err != nil {
		t.Fatalf("q1.Close() error: %v", err)
	}

	// Restore into a new queue instance
	q2, err := NewMessageQueue(cfg)
	if err != nil {
		t.Fatalf("NewMessageQueue(2) error: %v", err)
	}
	if err := q2.Restore(); err != nil {
		t.Fatalf("q2.Restore() error: %v", err)
	}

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
