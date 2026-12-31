// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package queue

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"filippo.io/age"
)

var (
	// ErrQueueFull is returned when the queue has reached its RAM limit.
	ErrQueueFull = errors.New("queue: RAM limit exceeded")

	// ErrNotFound is returned when a message ID is not in the queue.
	ErrNotFound = errors.New("queue: message not found")

	// ErrCorruptedMessage is returned when a queued message fails decryption or checksum verification.
	ErrCorruptedMessage = errors.New("queue: corrupted message")
)

// QueuedMessage represents a message stored in the encrypted queue.
type QueuedMessage struct {
	ID            string    // Message-ID header or fallback hash
	From          string    // Envelope sender
	To            []string  // Envelope recipients
	EnqueuedAt    time.Time // When the message was queued
	EncryptedData []byte    // Age-encrypted message content
	Checksum      uint32    // CRC32 checksum of encrypted data
	Size          int64     // Size of encrypted data in bytes
	InOverflow    bool      // Whether message is in S3 overflow (Phase 05-02)
	OverflowKey   string    // S3 key if in overflow
}

// QueueConfig holds configuration for the message queue.
type QueueConfig struct {
	KeyPath      string           // Path to age identity file
	MaxRAMBytes  int64            // Maximum RAM usage (default 64MB)
	MaxMessages  int              // Maximum number of messages (default 10000)
	TTLHours     int              // Time-to-live in hours (default 168 = 7 days)
	SnapshotPath string           // Path for queue metadata snapshots
	Overflow     ObjectStore      // Optional S3-compatible overflow storage
	Clock        func() time.Time // Optional clock for deterministic time in tests
}

// MessageQueue manages an encrypted in-memory message queue.
type MessageQueue struct {
	mu                   sync.RWMutex
	snapshotMu           sync.Mutex
	messages             map[string]*QueuedMessage // Keyed by Message-ID
	order                []string                  // FIFO ordering of message IDs
	inFlight             map[string]bool           // Leased message IDs currently being delivered
	recipient            age.Recipient             // For encryption
	identity             age.Identity              // For decryption
	maxRAMBytes          int64
	currentRAMBytes      int64
	currentInMemoryCount int
	snapshotPath         string
	maxMessages          int
	ttlHours             int
	overflow             ObjectStore // S3-compatible overflow storage (nil if disabled)
	clock                func() time.Time
}

// Open creates a new encrypted message queue and automatically restores
// persisted snapshot and S3 overflow state when configured.
func Open(ctx context.Context, cfg QueueConfig) (*MessageQueue, error) {
	// Load or create age identity
	identity, err := LoadOrCreateIdentity(cfg.KeyPath)
	if err != nil {
		return nil, fmt.Errorf("load queue identity: %w", err)
	}

	// Set defaults
	maxRAMBytes := cfg.MaxRAMBytes
	if maxRAMBytes == 0 {
		maxRAMBytes = 64 * 1024 * 1024 // 64MB default
	}

	maxMessages := cfg.MaxMessages
	if maxMessages == 0 {
		maxMessages = 10000
	}

	ttlHours := cfg.TTLHours
	if ttlHours == 0 {
		ttlHours = 168 // 7 days default
	}

	clock := cfg.Clock
	if clock == nil {
		clock = time.Now
	}

	q := &MessageQueue{
		messages:     make(map[string]*QueuedMessage),
		order:        make([]string, 0),
		inFlight:     make(map[string]bool),
		recipient:    identity.Recipient(),
		identity:     identity,
		maxRAMBytes:  maxRAMBytes,
		snapshotPath: cfg.SnapshotPath,
		maxMessages:  maxMessages,
		ttlHours:     ttlHours,
		overflow:     cfg.Overflow,
		clock:        clock,
	}

	if cfg.SnapshotPath != "" || cfg.Overflow != nil {
		if err := q.RestoreContext(ctx); err != nil {
			return nil, fmt.Errorf("restore queue state: %w", err)
		}
	}

	return q, nil
}

// NewMessageQueue creates a new encrypted message queue.
// It delegates to Open(context.Background(), cfg).
func NewMessageQueue(cfg QueueConfig) (*MessageQueue, error) {
	return Open(context.Background(), cfg)
}

func (q *MessageQueue) now() time.Time {
	return q.clock()
}

// Enqueue adds a message to the queue with encryption.
// Returns ErrQueueFull if the queue has reached its RAM limit.
func (q *MessageQueue) Enqueue(ctx context.Context, from string, to []string, data io.Reader) error {
	// Read message data outside lock
	msgData, err := io.ReadAll(data)
	if err != nil {
		return fmt.Errorf("read message data: %w", err)
	}

	// Extract Message-ID from headers
	msgID, err := extractMessageID(msgData)
	if err != nil {
		// Generate fallback ID using SHA-256 hash
		hash := sha256.Sum256(msgData)
		msgID = fmt.Sprintf("<fallback-%s@darkpipe.local>", hex.EncodeToString(hash[:16]))
	}

	// Fast-path dedup check
	q.mu.RLock()
	_, exists := q.messages[msgID]
	q.mu.RUnlock()
	if exists {
		return nil
	}

	// Encrypt message outside lock
	encrypted, checksum, err := Encrypt(msgData, q.recipient)
	if err != nil {
		return fmt.Errorf("encrypt message: %w", err)
	}

	msgSize := int64(len(encrypted))
	now := q.now()

	// Single message exceeding RAM cap goes directly to S3 overflow if enabled
	if msgSize > q.maxRAMBytes {
		if q.overflow == nil {
			return ErrQueueFull
		}

		msg := &QueuedMessage{
			ID:            msgID,
			From:          from,
			To:            append([]string(nil), to...),
			EnqueuedAt:    now,
			EncryptedData: encrypted,
			Checksum:      checksum,
			Size:          msgSize,
			InOverflow:    true,
		}

		payload, err := packOverflowObject(msg, q.recipient)
		if err != nil {
			return fmt.Errorf("pack overflow message: %w", err)
		}
		key, err := q.overflow.Upload(ctx, msg.ID, payload)
		if err != nil {
			return fmt.Errorf("upload oversized message to overflow: %w", err)
		}
		msg.OverflowKey = key
		msg.EncryptedData = nil

		q.mu.Lock()
		if _, dup := q.messages[msgID]; dup {
			q.mu.Unlock()
			_ = q.overflow.Delete(ctx, key)
			return nil
		}
		q.messages[msgID] = msg
		q.order = append(q.order, msgID)
		q.mu.Unlock()

		if q.snapshotPath != "" {
			if err := q.Snapshot(); err != nil {
				log.Printf("WARNING: Failed to update queue snapshot after overflow upload: %v", err)
			}
		}
		return nil
	}

	q.mu.Lock()
	if _, dup := q.messages[msgID]; dup {
		q.mu.Unlock()
		return nil
	}

	// Check message count limit when overflow is disabled
	if q.currentInMemoryCount >= q.maxMessages && q.overflow == nil {
		q.mu.Unlock()
		return ErrQueueFull
	}

	var spilled bool
	// Spill oldest in-memory messages if in-memory message count cap or RAM cap is reached
	neededSlots := 0
	if q.currentInMemoryCount >= q.maxMessages {
		neededSlots = q.currentInMemoryCount - q.maxMessages + 1
	}
	neededBytes := int64(0)
	if q.currentRAMBytes+msgSize > q.maxRAMBytes {
		if q.overflow == nil {
			q.mu.Unlock()
			return ErrQueueFull
		}
		neededBytes = (q.currentRAMBytes + msgSize) - q.maxRAMBytes
	}

	if neededSlots > 0 || neededBytes > 0 {
		spilledCount, err := q.overflowOldestMessagesLocked(ctx, neededBytes, neededSlots)
		if err != nil {
			q.mu.Unlock()
			return fmt.Errorf("overflow messages: %w", err)
		}
		spilled = spilledCount > 0
		if _, dup := q.messages[msgID]; dup {
			q.mu.Unlock()
			if spilled && q.snapshotPath != "" {
				if err := q.Snapshot(); err != nil {
					log.Printf("WARNING: Failed to update queue snapshot after overflow: %v", err)
				}
			}
			return nil
		}
	}

	// Add to queue
	msg := &QueuedMessage{
		ID:            msgID,
		From:          from,
		To:            append([]string(nil), to...),
		EnqueuedAt:    now,
		EncryptedData: encrypted,
		Checksum:      checksum,
		Size:          msgSize,
		InOverflow:    false,
		OverflowKey:   "",
	}

	q.messages[msgID] = msg
	q.order = append(q.order, msgID)
	q.currentRAMBytes += msgSize
	q.currentInMemoryCount++
	q.mu.Unlock()

	if spilled && q.snapshotPath != "" {
		if err := q.Snapshot(); err != nil {
			log.Printf("WARNING: Failed to update queue snapshot after overflow: %v", err)
		}
	}

	return nil
}

// lease marks a message in-flight, retrieves and decrypts its payload without
// removing it from the queue. Callers must follow with ack or nack.
func (q *MessageQueue) lease(ctx context.Context, id string) (*QueuedMessage, []byte, error) {
	q.mu.Lock()
	msg, exists := q.messages[id]
	if !exists || q.inFlight[id] {
		q.mu.Unlock()
		return nil, nil, ErrNotFound
	}
	q.inFlight[id] = true

	msgCopy := &QueuedMessage{
		ID:            msg.ID,
		From:          msg.From,
		To:            append([]string(nil), msg.To...),
		EnqueuedAt:    msg.EnqueuedAt,
		EncryptedData: msg.EncryptedData,
		Checksum:      msg.Checksum,
		Size:          msg.Size,
		InOverflow:    msg.InOverflow,
		OverflowKey:   msg.OverflowKey,
	}
	q.mu.Unlock()

	// Retrieve encrypted data (from RAM or S3) outside q.mu
	encryptedData := msgCopy.EncryptedData
	if msgCopy.InOverflow {
		if q.overflow == nil {
			q.nack(id)
			return nil, nil, fmt.Errorf("message in overflow but overflow storage not available")
		}

		rawBlob, err := q.overflow.Download(ctx, msgCopy.OverflowKey)
		if err != nil {
			q.mu.Lock()
			delete(q.inFlight, id)
			if errors.Is(err, ErrOverflowNotFound) || errors.Is(err, os.ErrNotExist) {
				q.removeLocked(id)
				q.mu.Unlock()
				if q.snapshotPath != "" {
					if snapErr := q.Snapshot(); snapErr != nil {
						log.Printf("WARNING: Failed to update queue snapshot: %v", snapErr)
					}
				}
				return nil, nil, fmt.Errorf("%w: %v", ErrOverflowNotFound, err)
			}
			q.mu.Unlock()
			return nil, nil, fmt.Errorf("download from overflow: %w", err)
		}

		_, encryptedData, _, err = unpackOverflowObject(rawBlob, q.identity)
		if err != nil {
			q.mu.Lock()
			delete(q.inFlight, id)
			q.removeLocked(id)
			q.mu.Unlock()
			return nil, nil, fmt.Errorf("%w: %v", ErrCorruptedMessage, err)
		}
	}

	// Decrypt message
	plaintext, err := Decrypt(encryptedData, msgCopy.Checksum, q.identity)
	if err != nil {
		// Quarantine/pop permanently corrupted item so it doesn't stall the queue forever
		q.mu.Lock()
		delete(q.inFlight, id)
		q.removeLocked(id)
		q.mu.Unlock()
		return nil, nil, fmt.Errorf("%w: %v", ErrCorruptedMessage, err)
	}

	return msgCopy, plaintext, nil
}

// ack permanently removes a leased message from the queue, deletes its S3
// overflow object if any, and updates the snapshot.
func (q *MessageQueue) ack(ctx context.Context, id string) {
	q.mu.Lock()
	delete(q.inFlight, id)
	msg, exists := q.messages[id]
	var inOverflow bool
	var overflowKey string
	if exists {
		inOverflow = msg.InOverflow
		overflowKey = msg.OverflowKey
		q.removeLocked(id)
	}
	q.mu.Unlock()

	if inOverflow && overflowKey != "" {
		if q.overflow != nil {
			if err := q.overflow.Delete(ctx, overflowKey); err != nil {
				log.Printf("WARNING: Failed to delete overflow message %s from S3: %v", overflowKey, err)
			}
		}
		if q.snapshotPath != "" {
			if err := q.Snapshot(); err != nil {
				log.Printf("WARNING: Failed to update queue snapshot: %v", err)
			}
		}
	}
}

// nack releases the in-flight lease on a message while preserving its original
// EnqueuedAt, FIFO order, ciphertext, and OverflowKey.
func (q *MessageQueue) nack(id string) {
	q.mu.Lock()
	delete(q.inFlight, id)
	q.mu.Unlock()
}

// Dequeue removes a message from the queue, decrypts it, and returns the plaintext.
// If the message is in overflow storage, it retrieves it from S3 first.
func (q *MessageQueue) Dequeue(ctx context.Context, id string) (*QueuedMessage, []byte, error) {
	msg, plaintext, err := q.lease(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	q.ack(ctx, id)
	return msg, plaintext, nil
}

// removeLocked removes a message from q.messages and q.order and updates currentRAMBytes.
// Caller must hold q.mu.Lock().
func (q *MessageQueue) removeLocked(id string) {
	msg, exists := q.messages[id]
	if !exists {
		return
	}
	delete(q.messages, id)
	if !msg.InOverflow {
		q.currentRAMBytes -= msg.Size
		q.currentInMemoryCount--
	}
	for i, oid := range q.order {
		if oid == id {
			q.order = append(q.order[:i], q.order[i+1:]...)
			break
		}
	}
}

// Len returns the number of messages in the queue.
func (q *MessageQueue) Len() int {
	q.mu.RLock()
	defer q.mu.RUnlock()
	return len(q.messages)
}

// RAMUsage returns the current RAM usage in bytes.
func (q *MessageQueue) RAMUsage() int64 {
	q.mu.RLock()
	defer q.mu.RUnlock()
	return q.currentRAMBytes
}

// PurgeExpired removes messages older than the TTL.
// Returns the number of messages purged.
func (q *MessageQueue) PurgeExpired(ctx context.Context) int {
	q.mu.Lock()
	expireTime := q.now().Add(-time.Duration(q.ttlHours) * time.Hour)
	purged := 0
	overflow := q.overflow
	var overflowKeys []string

	// Build new order slice without expired messages
	newOrder := make([]string, 0, len(q.order))
	for _, id := range q.order {
		msg := q.messages[id]
		if msg.EnqueuedAt.Before(expireTime) {
			// Expired - remove
			delete(q.messages, id)
			if !msg.InOverflow {
				q.currentRAMBytes -= msg.Size
				q.currentInMemoryCount--
			} else if msg.OverflowKey != "" {
				overflowKeys = append(overflowKeys, msg.OverflowKey)
			}
			purged++
		} else {
			newOrder = append(newOrder, id)
		}
	}
	q.order = newOrder
	q.mu.Unlock()

	if overflow != nil && len(overflowKeys) > 0 {
		for _, key := range overflowKeys {
			if err := overflow.Delete(ctx, key); err != nil {
				log.Printf("WARNING: Failed to delete expired overflow message %s: %v", key, err)
			}
		}
		if q.snapshotPath != "" {
			if err := q.Snapshot(); err != nil {
				log.Printf("WARNING: Failed to update queue snapshot after purge: %v", err)
			}
		}
	}

	return purged
}

type snapshotMessage struct {
	ID          string    `json:"id"`
	From        string    `json:"from"`
	To          []string  `json:"to"`
	EnqueuedAt  time.Time `json:"enqueued_at"`
	Checksum    uint32    `json:"checksum,omitempty"`
	Size        int64     `json:"size"`
	InOverflow  bool      `json:"in_overflow"`
	OverflowKey string    `json:"overflow_key,omitempty"`
}

type snapshot struct {
	CreatedAt time.Time         `json:"created_at"`
	Messages  []snapshotMessage `json:"messages"`
}

// Snapshot writes queue metadata to disk atomically.
// Only metadata is persisted (encrypted data stays in memory).
func (q *MessageQueue) Snapshot() error {
	if q.snapshotPath == "" {
		return nil
	}

	q.mu.RLock()
	snap := snapshot{
		CreatedAt: q.now(),
		Messages:  make([]snapshotMessage, 0, len(q.order)),
	}

	for _, id := range q.order {
		msg := q.messages[id]
		snap.Messages = append(snap.Messages, snapshotMessage{
			ID:          msg.ID,
			From:        msg.From,
			To:          append([]string(nil), msg.To...),
			EnqueuedAt:  msg.EnqueuedAt,
			Checksum:    msg.Checksum,
			Size:        msg.Size,
			InOverflow:  msg.InOverflow,
			OverflowKey: msg.OverflowKey,
		})
	}
	q.mu.RUnlock()

	return q.writeSnapshot(snap)
}

func (q *MessageQueue) writeSnapshot(snap snapshot) error {
	if q.snapshotPath == "" {
		return nil
	}

	q.snapshotMu.Lock()
	defer q.snapshotMu.Unlock()

	// Marshal to JSON
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal snapshot: %w", err)
	}

	// Atomic write: ensure dir exists, then temp file + fsync + rename
	dir := filepath.Dir(q.snapshotPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create snapshot directory: %w", err)
	}
	tmpFile, err := os.CreateTemp(dir, "snapshot-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp snapshot file: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath) // Clean up on error

	if _, err := tmpFile.Write(data); err != nil {
		tmpFile.Close()
		return fmt.Errorf("write snapshot: %w", err)
	}

	if err := tmpFile.Sync(); err != nil {
		tmpFile.Close()
		return fmt.Errorf("sync snapshot: %w", err)
	}

	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close snapshot: %w", err)
	}

	// Atomic rename
	if err := os.Rename(tmpPath, q.snapshotPath); err != nil {
		return fmt.Errorf("rename snapshot: %w", err)
	}

	return nil
}

// Restore loads recoverable queue metadata from the configured snapshot path.
// Overflow messages are re-queued so they can be fetched from S3 and delivered;
// RAM-only messages are skipped since their encrypted payloads are not persisted.
func (q *MessageQueue) Restore() error {
	return q.RestoreContext(context.Background())
}

// RestoreContext loads recoverable queue metadata from snapshot.json and
// reconciles with S3 overflow storage (dropping stale snapshot entries whose
// S3 objects are gone, and recovering orphaned DPQ1 objects created before a crash).
func (q *MessageQueue) RestoreContext(ctx context.Context) error {
	var snapMessages []snapshotMessage
	if q.snapshotPath != "" {
		data, err := os.ReadFile(q.snapshotPath)
		if err != nil {
			if !os.IsNotExist(err) {
				return fmt.Errorf("read snapshot %s: %w", q.snapshotPath, err)
			}
		} else {
			var snap snapshot
			if err := json.Unmarshal(data, &snap); err != nil {
				return fmt.Errorf("unmarshal snapshot %s: %w", q.snapshotPath, err)
			}
			snapMessages = snap.Messages
		}
	}

	var restored []*QueuedMessage

	if q.overflow != nil {
		keys, err := q.overflow.List(ctx, "darkpipe/queue/")
		if err != nil {
			return fmt.Errorf("list overflow objects: %w", err)
		}

		s3Keys := make(map[string]struct{}, len(keys))
		for _, k := range keys {
			s3Keys[k] = struct{}{}
		}

		knownKeys := make(map[string]struct{})
		for _, sm := range snapMessages {
			if !sm.InOverflow || sm.OverflowKey == "" {
				continue
			}
			if _, exists := s3Keys[sm.OverflowKey]; !exists {
				// Stale snapshot entry: object already delivered/deleted from S3 (#131)
				continue
			}
			knownKeys[sm.OverflowKey] = struct{}{}
			restored = append(restored, &QueuedMessage{
				ID:          sm.ID,
				From:        sm.From,
				To:          sm.To,
				EnqueuedAt:  sm.EnqueuedAt,
				Checksum:    sm.Checksum,
				Size:        sm.Size,
				InOverflow:  true,
				OverflowKey: sm.OverflowKey,
			})
		}

		expireTime := q.now().Add(-time.Duration(q.ttlHours) * time.Hour)
		for _, key := range keys {
			if _, known := knownKeys[key]; known {
				continue
			}

			rawBlob, err := q.overflow.Download(ctx, key)
			if err != nil {
				if errors.Is(err, ErrOverflowNotFound) || errors.Is(err, os.ErrNotExist) {
					continue
				}
				log.Printf("WARNING: Failed to download orphaned overflow object %s: %v", key, err)
				continue
			}

			meta, _, isDPQ1, err := unpackOverflowObject(rawBlob, q.identity)
			if err != nil || !isDPQ1 {
				log.Printf("WARNING: Deleting undecryptable/corrupted orphaned overflow object %s: %v", key, err)
				if delErr := q.overflow.Delete(ctx, key); delErr != nil {
					log.Printf("WARNING: Failed to delete corrupted orphaned overflow object %s: %v", key, delErr)
				}
				continue
			}

			if meta.EnqueuedAt.Before(expireTime) {
				if delErr := q.overflow.Delete(ctx, key); delErr != nil {
					log.Printf("WARNING: Failed to delete expired orphaned overflow object %s: %v", key, delErr)
				}
				continue
			}

			restored = append(restored, &QueuedMessage{
				ID:          meta.ID,
				From:        meta.From,
				To:          meta.To,
				EnqueuedAt:  meta.EnqueuedAt,
				Checksum:    meta.Checksum,
				Size:        meta.Size,
				InOverflow:  true,
				OverflowKey: key,
			})
		}
	} else {
		for _, sm := range snapMessages {
			if !sm.InOverflow || sm.OverflowKey == "" {
				continue
			}
			restored = append(restored, &QueuedMessage{
				ID:          sm.ID,
				From:        sm.From,
				To:          sm.To,
				EnqueuedAt:  sm.EnqueuedAt,
				Checksum:    sm.Checksum,
				Size:        sm.Size,
				InOverflow:  true,
				OverflowKey: sm.OverflowKey,
			})
		}
	}

	sort.SliceStable(restored, func(i, j int) bool {
		return restored[i].EnqueuedAt.Before(restored[j].EnqueuedAt)
	})

	q.mu.Lock()
	if q.messages == nil {
		q.messages = make(map[string]*QueuedMessage)
	}

	for _, msg := range restored {
		if _, exists := q.messages[msg.ID]; exists {
			continue
		}
		q.messages[msg.ID] = msg
		q.order = append(q.order, msg.ID)
	}
	q.mu.Unlock()

	if q.snapshotPath != "" {
		if err := q.Snapshot(); err != nil {
			log.Printf("WARNING: Failed to persist reconciled queue snapshot: %v", err)
		}
	}

	return nil
}

// Close writes a final snapshot and cleans up resources.
func (q *MessageQueue) Close() error {
	if q.snapshotPath != "" {
		return q.Snapshot()
	}
	return nil
}

// extractMessageID extracts the Message-ID header from an RFC 5322 message.
func extractMessageID(data []byte) (string, error) {
	// Fallback: scan for Message-ID header manually (simple but works)
	lines := string(data)
	prefix := "Message-ID:"
	start := 0
	for {
		idx := findHeaderLine(lines[start:], prefix)
		if idx == -1 {
			break
		}
		start += idx
		end := start + len(prefix)

		// Find end of line
		lineEnd := end
		for lineEnd < len(lines) && lines[lineEnd] != '\n' {
			lineEnd++
		}

		// Extract value
		value := strings.TrimSpace(lines[end:lineEnd])
		if value != "" {
			return value, nil
		}

		start = lineEnd + 1
		if start >= len(lines) {
			break
		}
	}

	return "", errors.New("Message-ID header not found")
}

// findHeaderLine finds a header line (case-insensitive).
func findHeaderLine(text, header string) int {
	lower := strings.ToLower(text)
	lowerHeader := strings.ToLower(header)

	idx := 0
	for {
		pos := strings.Index(lower[idx:], lowerHeader)
		if pos == -1 {
			return -1
		}
		// Check if it's at start of line
		if idx+pos == 0 || text[idx+pos-1] == '\n' {
			return idx + pos
		}
		idx += pos + 1
	}
}

// overflowOldestMessagesLocked spills oldest messages to S3 overflow storage
// until at least 'neededBytes' of RAM and 'neededSlots' in-memory slots are freed.
// Caller must hold q.mu.Lock(); this method temporarily releases q.mu during S3 uploads.
func (q *MessageQueue) overflowOldestMessagesLocked(ctx context.Context, neededBytes int64, neededSlots int) (int, error) {
	if q.overflow == nil {
		return 0, fmt.Errorf("overflow storage not configured")
	}

	type spillCandidate struct {
		id      string
		payload []byte
	}
	var candidates []spillCandidate
	freedBytes := int64(0)
	freedSlots := 0

	// Select oldest in-memory messages (FIFO order) while holding q.mu
	for _, id := range q.order {
		if freedBytes >= neededBytes && freedSlots >= neededSlots {
			break
		}
		msg := q.messages[id]
		if msg == nil || msg.InOverflow {
			continue
		}
		payload, err := packOverflowObject(msg, q.recipient)
		if err != nil {
			return 0, fmt.Errorf("pack message %s for overflow: %w", msg.ID, err)
		}
		candidates = append(candidates, spillCandidate{id: id, payload: payload})
		freedBytes += msg.Size
		freedSlots++
	}

	if len(candidates) == 0 {
		return 0, nil
	}

	// Upload to S3 without holding q.mu
	q.mu.Unlock()
	type uploadedSpill struct {
		id  string
		key string
	}
	uploaded := make([]uploadedSpill, 0, len(candidates))
	var uploadErr error
	for _, c := range candidates {
		key, err := q.overflow.Upload(ctx, c.id, c.payload)
		if err != nil {
			uploadErr = fmt.Errorf("upload message %s to overflow: %w", c.id, err)
			break
		}
		uploaded = append(uploaded, uploadedSpill{id: c.id, key: key})
	}
	q.mu.Lock()

	spilled := 0
	for _, u := range uploaded {
		msg, exists := q.messages[u.id]
		if !exists || msg.InOverflow {
			continue
		}
		msg.InOverflow = true
		msg.OverflowKey = u.key
		q.currentRAMBytes -= msg.Size
		q.currentInMemoryCount--
		msg.EncryptedData = nil
		spilled++
	}

	if uploadErr != nil {
		return spilled, uploadErr
	}
	return spilled, nil
}
