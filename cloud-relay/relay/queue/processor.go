// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package queue

import (
	"bytes"
	"context"
	"errors"
	"log"
	"time"

	"github.com/cenkalti/backoff/v4"
)

// DeliverFunc delivers a single dequeued message.
type DeliverFunc func(ctx context.Context, from string, to []string, body []byte) error

// StartProcessor starts a background goroutine that drains the queue
// by attempting to deliver messages via deliver.
// It ticks at the specified interval and processes up to 10 messages per tick.
func (q *MessageQueue) StartProcessor(ctx context.Context, deliver DeliverFunc, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	log.Printf("Queue processor started (interval=%s)", interval)

	for {
		select {
		case <-ctx.Done():
			log.Println("Queue processor stopped")
			return
		case <-ticker.C:
			// Purge expired messages first
			purged := q.PurgeExpired(ctx)
			if purged > 0 {
				log.Printf("Purged %d expired messages from queue", purged)
			}

			// Process queue if not empty
			if q.Len() > 0 {
				q.processQueue(ctx, deliver)
			}
		}
	}
}

// processQueue attempts to deliver queued messages in FIFO order.
// Processes at most 10 messages per call to prevent thundering herd.
// Stops on first transport failure (home device likely still offline).
func (q *MessageQueue) processQueue(ctx context.Context, deliver DeliverFunc) {
	const maxBatchSize = 10

	// Purge expired messages first (happens before getting batch)
	purged := q.PurgeExpired(ctx)
	if purged > 0 {
		log.Printf("Purged %d expired messages from queue during batch processing", purged)
	}

	q.mu.RLock()
	// Get up to 10 message IDs in FIFO order
	batch := make([]string, 0, maxBatchSize)
	for i := 0; i < len(q.order) && i < maxBatchSize; i++ {
		batch = append(batch, q.order[i])
	}
	q.mu.RUnlock()

	if len(batch) == 0 {
		return
	}

	log.Printf("Processing %d queued messages...", len(batch))

	delivered := 0
	for _, id := range batch {
		if err := q.processSingle(ctx, deliver, id); err != nil {
			// Transport failure - stop processing (home device likely still offline)
			log.Printf("Queue delivery failed for %s: %v (stopping batch)", id, err)
			break
		}
		delivered++
	}

	if delivered > 0 {
		log.Printf("Delivered %d/%d queued messages", delivered, len(batch))
	}
}

// processSingle decrypts and delivers a single queued message.
func (q *MessageQueue) processSingle(ctx context.Context, deliver DeliverFunc, id string) error {
	// Check if message is in overflow (need to delete from S3 after delivery)
	q.mu.RLock()
	msg, exists := q.messages[id]
	var inOverflow bool
	var overflowKey string
	if exists {
		inOverflow = msg.InOverflow
		overflowKey = msg.OverflowKey
	}
	q.mu.RUnlock()

	// Dequeue and decrypt
	msg, plaintext, err := q.Dequeue(ctx, id)
	if err != nil {
		if errors.Is(err, ErrCorruptedMessage) {
			log.Printf("WARNING: Quarantined corrupted queued message %s: %v", id, err)
			return nil
		}
		if errors.Is(err, ErrOverflowNotFound) {
			log.Printf("WARNING: Missing overflow object for queued message %s (skipping): %v", id, err)
			if q.snapshotPath != "" {
				if snapErr := q.Snapshot(); snapErr != nil {
					log.Printf("WARNING: Failed to update queue snapshot: %v", snapErr)
				}
			}
			return nil
		}
		if errors.Is(err, ErrNotFound) {
			// Message not found (might have been dequeued by another process)
			return nil
		}
		// Transient error (e.g. overflow download failure) - stop batch
		return err
	}

	// Attempt delivery with exponential backoff
	deliveryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	expBackoff := backoff.NewExponentialBackOff()
	expBackoff.InitialInterval = 1 * time.Second
	expBackoff.MaxInterval = 3 * time.Second
	expBackoff.MaxElapsedTime = 10 * time.Second

	retryFunc := func() error {
		return deliver(deliveryCtx, msg.From, msg.To, plaintext)
	}

	if err := backoff.Retry(retryFunc, backoff.WithContext(expBackoff, deliveryCtx)); err != nil {
		// Delivery failed - re-enqueue the message
		log.Printf("Failed to deliver queued message %s, re-enqueuing: %v", id, err)
		if enqErr := q.Enqueue(ctx, msg.From, msg.To, bytes.NewReader(plaintext)); enqErr != nil {
			log.Printf("ERROR: Failed to re-enqueue message %s: %v", id, enqErr)
		}
		return err
	}

	// Delivery succeeded - clean up overflow storage if needed
	if inOverflow && overflowKey != "" {
		q.mu.RLock()
		overflow := q.overflow
		q.mu.RUnlock()

		if overflow != nil {
			if err := overflow.Delete(ctx, overflowKey); err != nil {
				log.Printf("WARNING: Failed to delete overflow message %s from S3: %v", overflowKey, err)
			}
		}
		if q.snapshotPath != "" {
			if err := q.Snapshot(); err != nil {
				log.Printf("WARNING: Failed to update queue snapshot: %v", err)
			}
		}
	}

	return nil
}
