// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package tests provides end-to-end integration tests for the cloud relay.
//
// These tests verify the complete SMTP pipeline: SMTP client -> go-smtp server
// -> session -> forward.Pipeline -> forward.Dialer -> loopback home SMTP server.
package tests

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/smtp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/darkpipe/darkpipe/cloud-relay/relay/config"
	"github.com/darkpipe/darkpipe/cloud-relay/relay/forward"
	"github.com/darkpipe/darkpipe/cloud-relay/relay/queue"
	smtpserver "github.com/darkpipe/darkpipe/cloud-relay/relay/smtp"
	gosmtp "github.com/emersion/go-smtp"
)

type capturedMail struct {
	From string
	To   []string
	Body string
}

type homeSMTPBackend struct {
	mu       sync.Mutex
	received []capturedMail
	notify   chan struct{}
}

func newHomeSMTPBackend() *homeSMTPBackend {
	return &homeSMTPBackend{
		notify: make(chan struct{}, 16),
	}
}

func (b *homeSMTPBackend) NewSession(_ *gosmtp.Conn) (gosmtp.Session, error) {
	return &homeSMTPSession{backend: b}, nil
}

func (b *homeSMTPBackend) Received() []capturedMail {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]capturedMail, len(b.received))
	copy(out, b.received)
	return out
}

type homeSMTPSession struct {
	backend *homeSMTPBackend
	from    string
	to      []string
}

func (s *homeSMTPSession) Mail(from string, _ *gosmtp.MailOptions) error {
	s.from = from
	return nil
}

func (s *homeSMTPSession) Rcpt(to string, _ *gosmtp.RcptOptions) error {
	s.to = append(s.to, to)
	return nil
}

func (s *homeSMTPSession) Data(r io.Reader) error {
	body, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	s.backend.mu.Lock()
	s.backend.received = append(s.backend.received, capturedMail{
		From: s.from,
		To:   append([]string(nil), s.to...),
		Body: string(body),
	})
	s.backend.mu.Unlock()
	select {
	case s.backend.notify <- struct{}{}:
	default:
	}
	return nil
}

func (s *homeSMTPSession) Reset() {
	s.from = ""
	s.to = nil
}

func (s *homeSMTPSession) Logout() error { return nil }

func startLoopbackHomeSMTP(t *testing.T) (string, *homeSMTPBackend) {
	t.Helper()

	backend := newHomeSMTPBackend()
	srv := gosmtp.NewServer(backend)
	srv.Domain = "home.darkpipe.local"
	srv.AllowInsecureAuth = true

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen(home): %v", err)
	}
	go func() {
		_ = srv.Serve(ln)
	}()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	return ln.Addr().String(), backend
}

func startTestServer(t *testing.T, fwd forward.Forwarder) string {
	t.Helper()

	cfg := &config.Config{
		ListenAddr:      "127.0.0.1:0",
		MaxMessageBytes: 10 * 1024 * 1024,
		ReadTimeout:     10 * time.Second,
		WriteTimeout:    10 * time.Second,
	}

	server := smtpserver.NewServer(fwd, cfg)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}

	go func() {
		if err := server.Serve(listener); err != nil {
			t.Logf("Server error: %v", err)
		}
	}()

	t.Cleanup(func() {
		_ = server.Close()
		_ = listener.Close()
	})

	return listener.Addr().String()
}

type toggleDialer struct {
	mu      sync.RWMutex
	online  bool
	dialer  forward.Dialer
	offline error
}

func (d *toggleDialer) SetOnline(online bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.online = online
}

func (d *toggleDialer) DialContext(ctx context.Context) (net.Conn, error) {
	d.mu.RLock()
	online := d.online
	d.mu.RUnlock()
	if !online {
		return nil, d.offline
	}
	return d.dialer.DialContext(ctx)
}

func TestIntegration_SMTPRelayFlow(t *testing.T) {
	t.Parallel()

	homeAddr, homeBackend := startLoopbackHomeSMTP(t)
	pipeline, err := forward.NewPipeline(forward.PipelineConfig{
		Dialer: forward.NewWireGuardDialer(homeAddr),
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer pipeline.Close()

	serverAddr := startTestServer(t, pipeline)

	from := "sender@example.com"
	to := []string{"recipient@example.com"}
	message := []byte("Subject: Integration Test\r\n\r\nThis is a test message from the integration test.\r\n")

	if err := smtp.SendMail(serverAddr, nil, from, to, message); err != nil {
		t.Fatalf("SendMail: %v", err)
	}

	calls := homeBackend.Received()
	if len(calls) != 1 {
		t.Fatalf("home received = %d, want 1", len(calls))
	}

	call := calls[0]
	if call.From != from {
		t.Errorf("forwarded from = %q, want %q", call.From, from)
	}
	if len(call.To) != 1 || call.To[0] != to[0] {
		t.Errorf("forwarded to = %v, want %v", call.To, to)
	}
	if !strings.Contains(call.Body, "Integration Test") {
		t.Errorf("message data doesn't contain subject: %s", call.Body)
	}
	if !strings.Contains(call.Body, "test message from the integration test") {
		t.Errorf("message data doesn't contain body: %s", call.Body)
	}
}

func TestIntegration_MultipleRecipients(t *testing.T) {
	t.Parallel()

	homeAddr, homeBackend := startLoopbackHomeSMTP(t)
	pipeline, err := forward.NewPipeline(forward.PipelineConfig{
		Dialer: forward.NewWireGuardDialer(homeAddr),
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer pipeline.Close()

	serverAddr := startTestServer(t, pipeline)

	from := "sender@example.com"
	to := []string{
		"recipient1@example.com",
		"recipient2@example.com",
		"recipient3@example.com",
	}
	message := []byte("Subject: Multiple Recipients\r\n\r\nTest with multiple recipients.\r\n")

	if err := smtp.SendMail(serverAddr, nil, from, to, message); err != nil {
		t.Fatalf("SendMail: %v", err)
	}

	calls := homeBackend.Received()
	if len(calls) != 1 {
		t.Fatalf("home received = %d, want 1", len(calls))
	}

	call := calls[0]
	if len(call.To) != 3 {
		t.Fatalf("forwarded to count = %d, want 3", len(call.To))
	}
	for i, expectedTo := range to {
		if call.To[i] != expectedTo {
			t.Errorf("forwarded to[%d] = %q, want %q", i, call.To[i], expectedTo)
		}
	}
}

func TestIntegration_LargeMessage(t *testing.T) {
	t.Parallel()

	homeAddr, homeBackend := startLoopbackHomeSMTP(t)
	pipeline, err := forward.NewPipeline(forward.PipelineConfig{
		Dialer: forward.NewWireGuardDialer(homeAddr),
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer pipeline.Close()

	serverAddr := startTestServer(t, pipeline)

	bodyLines := make([]string, 100)
	for i := range bodyLines {
		bodyLines[i] = strings.Repeat("X", 70)
	}
	largeBody := strings.Join(bodyLines, "\r\n")
	message := []byte("Subject: Large Message\r\n\r\n" + largeBody + "\r\n")

	if err := smtp.SendMail(serverAddr, nil, "sender@example.com", []string{"recipient@example.com"}, message); err != nil {
		t.Fatalf("SendMail: %v", err)
	}

	calls := homeBackend.Received()
	if len(calls) != 1 {
		t.Fatalf("home received = %d, want 1", len(calls))
	}

	call := calls[0]
	if !strings.Contains(call.Body, strings.Repeat("X", 70)) {
		t.Errorf("large message body not fully received (got %d bytes)", len(call.Body))
	}
	if len(call.Body) < 7000 {
		t.Errorf("message body too small: got %d bytes, want at least 7000", len(call.Body))
	}
}

func TestIntegration_EphemeralBehavior(t *testing.T) {
	t.Parallel()

	homeAddr, homeBackend := startLoopbackHomeSMTP(t)
	pipeline, err := forward.NewPipeline(forward.PipelineConfig{
		Dialer: forward.NewWireGuardDialer(homeAddr),
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer pipeline.Close()

	serverAddr := startTestServer(t, pipeline)

	from1 := "sender1@example.com"
	to1 := []string{"recipient1@example.com"}
	message1 := []byte("Subject: First\r\n\r\nFirst message\r\n")
	if err := smtp.SendMail(serverAddr, nil, from1, to1, message1); err != nil {
		t.Fatalf("SendMail(1): %v", err)
	}

	from2 := "sender2@example.com"
	to2 := []string{"recipient2@example.com"}
	message2 := []byte("Subject: Second\r\n\r\nSecond message\r\n")
	if err := smtp.SendMail(serverAddr, nil, from2, to2, message2); err != nil {
		t.Fatalf("SendMail(2): %v", err)
	}

	calls := homeBackend.Received()
	if len(calls) != 2 {
		t.Fatalf("home received = %d, want 2", len(calls))
	}

	if calls[0].From != from1 || calls[0].To[0] != to1[0] || strings.Contains(calls[0].Body, "Second message") {
		t.Errorf("first call contaminated or mismatched: %+v", calls[0])
	}
	if calls[1].From != from2 || calls[1].To[0] != to2[0] || strings.Contains(calls[1].Body, "First message") {
		t.Errorf("second call contaminated or mismatched: %+v", calls[1])
	}
}

func TestIntegration_QueueOnOffline(t *testing.T) {
	t.Parallel()

	homeAddr, homeBackend := startLoopbackHomeSMTP(t)
	dialer := &toggleDialer{
		online:  false,
		dialer:  forward.NewWireGuardDialer(homeAddr),
		offline: errors.New("home device offline"),
	}

	msgQueue, err := queue.NewMessageQueue(queue.QueueConfig{
		KeyPath:     t.TempDir() + "/identity",
		MaxRAMBytes: 1024 * 1024,
		MaxMessages: 10,
		TTLHours:    1,
	})
	if err != nil {
		t.Fatalf("NewMessageQueue: %v", err)
	}

	pipeline, err := forward.NewPipeline(forward.PipelineConfig{
		Dialer:        dialer,
		Queue:         msgQueue,
		DrainInterval: 25 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer pipeline.Close()

	from := "sender@example.com"
	to := []string{"recipient@example.com"}
	message := []byte("Message-ID: <test-queue-1@example.com>\r\nSubject: Queue Test\r\n\r\nTest message\r\n")

	if err := pipeline.Forward(context.Background(), forward.Message{From: from, To: to, Body: message}); err != nil {
		t.Fatalf("Forward (should queue): %v", err)
	}
	if msgQueue.Len() != 1 {
		t.Fatalf("queue length = %d, want 1", msgQueue.Len())
	}

	dialer.SetOnline(true)
	select {
	case <-homeBackend.notify:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for queued message delivery")
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && msgQueue.Len() > 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if msgQueue.Len() != 0 {
		t.Errorf("queue length after reconnect = %d, want 0", msgQueue.Len())
	}

	calls := homeBackend.Received()
	if len(calls) != 1 {
		t.Fatalf("delivery calls = %d, want 1", len(calls))
	}
	if calls[0].From != from || calls[0].To[0] != to[0] || !strings.Contains(calls[0].Body, "Queue Test") {
		t.Errorf("unexpected delivered mail: %+v", calls[0])
	}
}

func TestIntegration_QueueDisabledBounce(t *testing.T) {
	t.Parallel()

	pipeline, err := forward.NewPipeline(forward.PipelineConfig{
		Dialer: &toggleDialer{
			online:  false,
			offline: errors.New("home device offline"),
		},
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer pipeline.Close()

	serverAddr := startTestServer(t, pipeline)

	err = smtp.SendMail(serverAddr, nil, "sender@example.com", []string{"recipient@example.com"}, []byte("Subject: Queue Disabled Test\r\n\r\nTest message\r\n"))
	if err == nil {
		t.Fatal("SendMail: expected error when queue disabled and transport fails, got nil")
	}
	if !strings.Contains(err.Error(), "554") {
		t.Errorf("error = %q, want 554 bounce", err.Error())
	}
}

func TestIntegration_QueueEncryption(t *testing.T) {
	t.Parallel()

	msgQueue, err := queue.NewMessageQueue(queue.QueueConfig{
		KeyPath:     t.TempDir() + "/identity",
		MaxRAMBytes: 1024 * 1024,
		MaxMessages: 10,
		TTLHours:    1,
	})
	if err != nil {
		t.Fatalf("NewMessageQueue: %v", err)
	}

	pipeline, err := forward.NewPipeline(forward.PipelineConfig{
		Dialer: &toggleDialer{
			online:  false,
			offline: errors.New("home device offline"),
		},
		Queue:         msgQueue,
		DrainInterval: time.Hour,
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer pipeline.Close()

	knownPlaintext := "Hello, this is a test message with secret content"
	message := []byte("Message-ID: <encrypt-test@example.com>\r\nSubject: Encryption Test\r\n\r\n" + knownPlaintext + "\r\n")

	if err := pipeline.Forward(context.Background(), forward.Message{
		From: "sender@example.com",
		To:   []string{"recipient@example.com"},
		Body: message,
	}); err != nil {
		t.Fatalf("Forward: %v", err)
	}

	if msgQueue.Len() != 1 {
		t.Fatalf("queue length = %d, want 1", msgQueue.Len())
	}

	queuedMsg, plaintext, err := msgQueue.Dequeue(context.Background(), "<encrypt-test@example.com>")
	if err != nil {
		t.Fatalf("Dequeue: %v", err)
	}
	if queuedMsg.EncryptedData != nil && bytes.Contains(queuedMsg.EncryptedData, []byte(knownPlaintext)) {
		t.Error("EncryptedData contains plaintext (not encrypted!)")
	}
	if !bytes.Contains(plaintext, []byte(knownPlaintext)) {
		t.Errorf("decrypted plaintext missing original content: %s", plaintext)
	}
}

func TestIntegration_QueueDedup(t *testing.T) {
	t.Parallel()

	msgQueue, err := queue.NewMessageQueue(queue.QueueConfig{
		KeyPath:     t.TempDir() + "/identity",
		MaxRAMBytes: 1024 * 1024,
		MaxMessages: 10,
		TTLHours:    1,
	})
	if err != nil {
		t.Fatalf("NewMessageQueue: %v", err)
	}

	pipeline, err := forward.NewPipeline(forward.PipelineConfig{
		Dialer: &toggleDialer{
			online:  false,
			offline: errors.New("home device offline"),
		},
		Queue:         msgQueue,
		DrainInterval: time.Hour,
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer pipeline.Close()

	messageID := "<dedup-test@example.com>"
	if err := pipeline.Forward(context.Background(), forward.Message{
		From: "sender@example.com",
		To:   []string{"recipient@example.com"},
		Body: []byte("Message-ID: " + messageID + "\r\nSubject: First\r\n\r\nFirst body\r\n"),
	}); err != nil {
		t.Fatalf("Forward (first): %v", err)
	}

	if err := pipeline.Forward(context.Background(), forward.Message{
		From: "sender@example.com",
		To:   []string{"recipient@example.com"},
		Body: []byte("Message-ID: " + messageID + "\r\nSubject: Second\r\n\r\nSecond body\r\n"),
	}); err != nil {
		t.Fatalf("Forward (second): %v", err)
	}

	if msgQueue.Len() != 1 {
		t.Errorf("queue length = %d, want 1 (second message deduplicated)", msgQueue.Len())
	}
}

func TestIntegration_FullSMTPWithQueue(t *testing.T) {
	t.Parallel()

	homeAddr, homeBackend := startLoopbackHomeSMTP(t)
	dialer := &toggleDialer{
		online:  false,
		dialer:  forward.NewWireGuardDialer(homeAddr),
		offline: errors.New("home device offline"),
	}

	msgQueue, err := queue.NewMessageQueue(queue.QueueConfig{
		KeyPath:     t.TempDir() + "/identity",
		MaxRAMBytes: 1024 * 1024,
		MaxMessages: 10,
		TTLHours:    1,
	})
	if err != nil {
		t.Fatalf("NewMessageQueue: %v", err)
	}

	pipeline, err := forward.NewPipeline(forward.PipelineConfig{
		Dialer:        dialer,
		Queue:         msgQueue,
		DrainInterval: 25 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer pipeline.Close()

	serverAddr := startTestServer(t, pipeline)

	message := []byte("Message-ID: <smtp-queue-test@example.com>\r\nSubject: SMTP Queue Test\r\n\r\nTest message via SMTP\r\n")
	if err := smtp.SendMail(serverAddr, nil, "sender@example.com", []string{"recipient@example.com"}, message); err != nil {
		t.Fatalf("SendMail: %v", err)
	}

	if msgQueue.Len() != 1 {
		t.Fatalf("queue length = %d, want 1 (message queued)", msgQueue.Len())
	}

	dialer.SetOnline(true)
	select {
	case <-homeBackend.notify:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for queued SMTP delivery")
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && msgQueue.Len() > 0 {
		time.Sleep(10 * time.Millisecond)
	}

	calls := homeBackend.Received()
	if len(calls) != 1 || !strings.Contains(calls[0].Body, "SMTP Queue Test") {
		t.Fatalf("unexpected delivered calls: %+v", calls)
	}
	if msgQueue.Len() != 0 {
		t.Errorf("queue length after delivery = %d, want 0", msgQueue.Len())
	}
}
