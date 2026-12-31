// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package queue

import (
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
			// Process queue (PurgeExpired runs at the start of processQueue)
			q.processQueue(ctx, deliver)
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
	// Get up to 10 non-leased message IDs in FIFO order
	batch := make([]string, 0, maxBatchSize)
	for i := 0; i < len(q.order) && len(batch) < maxBatchSize; i++ {
		id := q.order[i]
		if !q.inFlight[id] {
			batch = append(batch, id)
		}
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

// processSingle leases, decrypts, and delivers a single queued message.
// On success it acks (removes from queue and cleans up overflow); on failure
// it nacks (releases the lease while preserving EnqueuedAt, FIFO order, and ciphertext).
func (q *MessageQueue) processSingle(ctx context.Context, deliver DeliverFunc, id string) error {
	// Lease and decrypt without removing from queue
	msg, plaintext, err := q.lease(ctx, id)
	if err != nil {
		if errors.Is(err, ErrCorruptedMessage) {
			log.Printf("WARNING: Quarantined corrupted queued message %s: %v", id, err)
			return nil
		}
		if errors.Is(err, ErrOverflowNotFound) {
			log.Printf("WARNING: Missing overflow object for queued message %s (skipping): %v", id, err)
			return nil
		}
		if errors.Is(err, ErrNotFound) {
			// Message not found or already leased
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
		// Delivery failed - release lease, preserving original EnqueuedAt, FIFO order, and S3 key
		log.Printf("Failed to deliver queued message %s, releasing lease: %v", id, err)
		q.nack(id)
		return err
	}

	// Delivery succeeded - remove from queue and clean up overflow storage
	q.ack(ctx, id)
	return nil
}
