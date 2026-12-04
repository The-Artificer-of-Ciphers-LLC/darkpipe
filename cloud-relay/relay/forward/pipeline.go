// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 The Artificer of Ciphers, LLC

package forward

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/darkpipe/darkpipe/cloud-relay/relay/queue"
	"github.com/emersion/go-smtp"
)

const (
	defaultAttemptTimeout = 10 * time.Second
	defaultDrainInterval  = 30 * time.Second
	defaultHeloDomain     = "relay.darkpipe.local"
)

// PipelineConfig configures a mail delivery Pipeline.
type PipelineConfig struct {
	Dialer         Dialer
	Queue          *queue.MessageQueue
	AttemptTimeout time.Duration
	DrainInterval  time.Duration
	HeloDomain     string
}

// Pipeline delivers mail over a Dialer using SMTP framing and optionally
// buffers failed deliveries in an encrypted MessageQueue for background drain.
type Pipeline struct {
	dialer         Dialer
	queue          *queue.MessageQueue
	attemptTimeout time.Duration
	drainInterval  time.Duration
	heloDomain     string

	cancel    context.CancelFunc
	done      chan struct{}
	closeOnce sync.Once
	closeErr  error
}

// NewPipeline creates a delivery Pipeline and starts its background queue drain
// goroutine when Queue is non-nil.
func NewPipeline(cfg PipelineConfig) (*Pipeline, error) {
	if cfg.Dialer == nil {
		return nil, errors.New("pipeline: dialer is required")
	}

	attemptTimeout := cfg.AttemptTimeout
	if attemptTimeout <= 0 {
		attemptTimeout = defaultAttemptTimeout
	}

	drainInterval := cfg.DrainInterval
	if drainInterval <= 0 {
		drainInterval = defaultDrainInterval
	}

	heloDomain := cfg.HeloDomain
	if heloDomain == "" {
		heloDomain = defaultHeloDomain
	}

	p := &Pipeline{
		dialer:         cfg.Dialer,
		queue:          cfg.Queue,
		attemptTimeout: attemptTimeout,
		drainInterval:  drainInterval,
		heloDomain:     heloDomain,
	}

	if p.queue != nil {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		p.cancel = cancel
		p.done = done
		go func() {
			defer close(done)
			p.queue.StartProcessor(ctx, p.deliverQueued, p.drainInterval)
		}()
	}

	return p, nil
}

// Forward attempts direct delivery via the configured Dialer. If direct delivery
// fails and a queue is configured, the message is encrypted and enqueued.
// If queuing is disabled or the queue is full, the transport error is returned.
func (p *Pipeline) Forward(ctx context.Context, msg Message) error {
	err := p.deliverDirect(ctx, msg)
	if err == nil {
		return nil
	}

	if p.queue == nil {
		return err
	}

	if enqErr := p.queue.Enqueue(ctx, msg.From, msg.To, bytes.NewReader(msg.Body)); enqErr != nil {
		return err
	}

	return nil
}

// Close stops the background queue drain goroutine and flushes/closes the queue.
func (p *Pipeline) Close() error {
	p.closeOnce.Do(func() {
		if p.cancel != nil {
			p.cancel()
			<-p.done
		}
		if p.queue != nil {
			p.closeErr = p.queue.Close()
		}
	})
	return p.closeErr
}

// Queue returns the configured MessageQueue, or nil if queuing is disabled.
func (p *Pipeline) Queue() *queue.MessageQueue {
	return p.queue
}

func (p *Pipeline) deliverQueued(ctx context.Context, from string, to []string, body []byte) error {
	return p.deliverDirect(ctx, Message{
		From: from,
		To:   to,
		Body: body,
	})
}

func (p *Pipeline) deliverDirect(ctx context.Context, msg Message) error {
	attemptCtx, cancel := context.WithTimeout(ctx, p.attemptTimeout)
	defer cancel()

	conn, err := p.dialer.DialContext(attemptCtx)
	if err != nil {
		return err
	}
	defer conn.Close()

	if deadline, ok := attemptCtx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	return p.sendOverConn(conn, msg)
}

func (p *Pipeline) sendOverConn(conn net.Conn, msg Message) error {
	smtpClient := smtp.NewClient(conn)
	defer smtpClient.Close()

	if err := smtpClient.Hello(p.heloDomain); err != nil {
		return fmt.Errorf("HELO: %w", err)
	}

	if err := smtpClient.Mail(msg.From, nil); err != nil {
		return fmt.Errorf("MAIL FROM: %w", err)
	}

	for _, rcpt := range msg.To {
		if err := smtpClient.Rcpt(rcpt, nil); err != nil {
			return fmt.Errorf("RCPT TO %s: %w", rcpt, err)
		}
	}

	w, err := smtpClient.Data()
	if err != nil {
		return fmt.Errorf("DATA: %w", err)
	}
	defer w.Close()

	if _, err := w.Write(msg.Body); err != nil {
		return fmt.Errorf("write message data: %w", err)
	}

	if err := w.Close(); err != nil {
		return fmt.Errorf("complete DATA: %w", err)
	}

	return smtpClient.Quit()
}
