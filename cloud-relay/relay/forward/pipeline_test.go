// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 The Artificer of Ciphers, LLC

package forward

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/darkpipe/darkpipe/cloud-relay/relay/queue"
	"github.com/darkpipe/darkpipe/transport/mtls/testutil"
	"github.com/emersion/go-smtp"
)

type capturedMail struct {
	From string
	To   []string
	Body string
}

type testSMTPBackend struct {
	mu       sync.Mutex
	received []capturedMail
	notify   chan struct{}
}

func newTestSMTPBackend() *testSMTPBackend {
	return &testSMTPBackend{
		notify: make(chan struct{}, 16),
	}
}

func (b *testSMTPBackend) NewSession(_ *smtp.Conn) (smtp.Session, error) {
	return &testSMTPSession{backend: b}, nil
}

func (b *testSMTPBackend) Received() []capturedMail {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]capturedMail, len(b.received))
	copy(out, b.received)
	return out
}

type testSMTPSession struct {
	backend *testSMTPBackend
	from    string
	to      []string
}

func (s *testSMTPSession) Mail(from string, _ *smtp.MailOptions) error {
	s.from = from
	return nil
}

func (s *testSMTPSession) Rcpt(to string, _ *smtp.RcptOptions) error {
	s.to = append(s.to, to)
	return nil
}

func (s *testSMTPSession) Data(r io.Reader) error {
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

func (s *testSMTPSession) Reset() {
	s.from = ""
	s.to = nil
}

func (s *testSMTPSession) Logout() error { return nil }

func startLoopbackSMTP(t *testing.T, tlsCfg *tls.Config) (string, *testSMTPBackend) {
	t.Helper()

	backend := newTestSMTPBackend()
	srv := smtp.NewServer(backend)
	srv.Domain = "home.darkpipe.local"
	srv.AllowInsecureAuth = true

	var ln net.Listener
	var err error
	if tlsCfg != nil {
		ln, err = tls.Listen("tcp", "127.0.0.1:0", tlsCfg)
	} else {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	return ln.Addr().String(), backend
}

type stubDialer struct {
	fn func(ctx context.Context) (net.Conn, error)
}

func (d stubDialer) DialContext(ctx context.Context) (net.Conn, error) {
	return d.fn(ctx)
}

func TestNewPipeline_RequiresDialer(t *testing.T) {
	t.Parallel()

	if _, err := NewPipeline(PipelineConfig{}); err == nil {
		t.Fatal("expected error when Dialer is nil")
	}
}

func TestPipeline_DirectLoopbackTCPDelivery(t *testing.T) {
	t.Parallel()

	addr, backend := startLoopbackSMTP(t, nil)
	p, err := NewPipeline(PipelineConfig{
		Dialer: NewWireGuardDialer(addr),
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer p.Close()

	msg := Message{
		From: "sender@example.com",
		To:   []string{"rcpt1@example.com", "rcpt2@example.com"},
		Body: []byte("Subject: TCP Test\r\n\r\nHello via WireGuard\r\n"),
	}
	if err := p.Forward(context.Background(), msg); err != nil {
		t.Fatalf("Forward: %v", err)
	}

	got := backend.Received()
	if len(got) != 1 {
		t.Fatalf("received = %d, want 1", len(got))
	}
	if got[0].From != msg.From || len(got[0].To) != 2 || !strings.Contains(got[0].Body, "Hello via WireGuard") {
		t.Fatalf("unexpected mail: %+v", got[0])
	}
}

func TestPipeline_DirectLoopbackMTLSDelivery(t *testing.T) {
	t.Parallel()

	certs := testutil.GenerateCertFiles(t, t.TempDir())
	serverCert, err := tls.LoadX509KeyPair(certs.ServerCert, certs.ServerKey)
	if err != nil {
		t.Fatalf("load server cert: %v", err)
	}
	caPEM, err := os.ReadFile(certs.CACert)
	if err != nil {
		t.Fatalf("read CA cert: %v", err)
	}
	caPool := x509.NewCertPool()
	if !caPool.AppendCertsFromPEM(caPEM) {
		t.Fatal("append CA cert")
	}

	addr, backend := startLoopbackSMTP(t, &tls.Config{
		Certificates: []tls.Certificate{serverCert},
		ClientCAs:    caPool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
	})

	dialer, err := NewMTLSDialer(certs.CACert, certs.ClientCert, certs.ClientKey, addr)
	if err != nil {
		t.Fatalf("NewMTLSDialer: %v", err)
	}
	p, err := NewPipeline(PipelineConfig{Dialer: dialer})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer p.Close()

	msg := Message{
		From: "sender@example.com",
		To:   []string{"rcpt@example.com"},
		Body: []byte("Subject: mTLS Test\r\n\r\nHello via mTLS\r\n"),
	}
	if err := p.Forward(context.Background(), msg); err != nil {
		t.Fatalf("Forward: %v", err)
	}

	got := backend.Received()
	if len(got) != 1 || !strings.Contains(got[0].Body, "Hello via mTLS") {
		t.Fatalf("unexpected mTLS mail: %+v", got)
	}
}

func TestPipeline_OfflineEnqueuesAndDrainsOnReconnect(t *testing.T) {
	t.Parallel()

	addr, backend := startLoopbackSMTP(t, nil)
	wgDialer := NewWireGuardDialer(addr)

	online := make(chan struct{})
	dialer := stubDialer{fn: func(ctx context.Context) (net.Conn, error) {
		select {
		case <-online:
			return wgDialer.DialContext(ctx)
		default:
			return nil, errors.New("home device offline")
		}
	}}

	tmpDir := t.TempDir()
	q, err := queue.NewMessageQueue(queue.QueueConfig{
		KeyPath:      filepath.Join(tmpDir, "identity"),
		MaxRAMBytes:  1024 * 1024,
		MaxMessages:  10,
		TTLHours:     1,
		SnapshotPath: filepath.Join(tmpDir, "snapshot.json"),
	})
	if err != nil {
		t.Fatalf("NewMessageQueue: %v", err)
	}

	p, err := NewPipeline(PipelineConfig{
		Dialer:        dialer,
		Queue:         q,
		DrainInterval: 25 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer p.Close()

	msg := Message{
		From: "sender@example.com",
		To:   []string{"rcpt@example.com"},
		Body: []byte("Message-ID: <drain-1@example.com>\r\nSubject: Drain\r\n\r\nQueued body\r\n"),
	}

	start := time.Now()
	if err := p.Forward(context.Background(), msg); err != nil {
		t.Fatalf("Forward (offline with queue): %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Forward took %s, expected fast-fail enqueue", elapsed)
	}
	if q.Len() != 1 {
		t.Fatalf("queue Len = %d, want 1", q.Len())
	}

	// Bring home device online and wait for background drain.
	close(online)
	select {
	case <-backend.notify:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for background drain delivery")
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && q.Len() > 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if q.Len() != 0 {
		t.Fatalf("queue Len = %d after drain, want 0", q.Len())
	}

	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tmpDir, "snapshot.json")); err != nil {
		t.Fatalf("expected queue snapshot flushed on Close: %v", err)
	}
}

func TestPipeline_QueueDisabledReturnsTransportError(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("connection refused")
	p, err := NewPipeline(PipelineConfig{
		Dialer: stubDialer{fn: func(context.Context) (net.Conn, error) {
			return nil, wantErr
		}},
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer p.Close()

	err = p.Forward(context.Background(), Message{
		From: "sender@example.com",
		To:   []string{"rcpt@example.com"},
		Body: []byte("Subject: Fail\r\n\r\nBody\r\n"),
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("Forward error = %v, want %v", err, wantErr)
	}
}

func TestPipeline_QueueFullReturnsTransportError(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("transport offline")
	q, err := queue.NewMessageQueue(queue.QueueConfig{
		KeyPath:     filepath.Join(t.TempDir(), "identity"),
		MaxRAMBytes: 1, // Force ErrQueueFull
		MaxMessages: 10,
		TTLHours:    1,
	})
	if err != nil {
		t.Fatalf("NewMessageQueue: %v", err)
	}

	p, err := NewPipeline(PipelineConfig{
		Dialer: stubDialer{fn: func(context.Context) (net.Conn, error) {
			return nil, wantErr
		}},
		Queue:         q,
		DrainInterval: time.Hour,
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer p.Close()

	err = p.Forward(context.Background(), Message{
		From: "sender@example.com",
		To:   []string{"rcpt@example.com"},
		Body: bytes.Repeat([]byte("A"), 200),
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("Forward error = %v, want %v when queue is full", err, wantErr)
	}
}

func TestPipeline_BoundedAttemptTimeout(t *testing.T) {
	t.Parallel()

	p, err := NewPipeline(PipelineConfig{
		Dialer: stubDialer{fn: func(ctx context.Context) (net.Conn, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}},
		AttemptTimeout: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer p.Close()

	start := time.Now()
	err = p.Forward(context.Background(), Message{
		From: "sender@example.com",
		To:   []string{"rcpt@example.com"},
		Body: []byte("Subject: Timeout\r\n\r\nBody\r\n"),
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Forward error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Forward took %s, expected ~50ms bounded timeout", elapsed)
	}
}
