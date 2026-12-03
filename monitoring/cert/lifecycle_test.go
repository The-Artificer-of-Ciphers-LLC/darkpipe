package cert

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type fakeWatcher struct {
	info *CertInfo
	err  error
}

func (f fakeWatcher) CheckCert(string) (*CertInfo, error) { return f.info, f.err }

type fakeRenewer struct{ err error }

func (f fakeRenewer) Renew(RotatorConfig) error { return f.err }

type fakeReloader struct{ err error }

func (f fakeReloader) ReloadServices() error { return f.err }

func TestLifecycle_NoRenew(t *testing.T) {
	m := NewLifecycleManager(
		fakeWatcher{info: &CertInfo{ShouldRenew: false}},
		fakeRenewer{},
		fakeReloader{},
	)
	res, err := m.Run("/tmp/cert.pem", RotatorConfig{})
	if err != nil { t.Fatalf("unexpected err: %v", err) }
	if !res.Checked || res.Renewed || res.Reloaded { t.Fatalf("unexpected result: %+v", res) }
}

func TestLifecycle_RenewAndReload(t *testing.T) {
	m := NewLifecycleManager(
		fakeWatcher{info: &CertInfo{ShouldRenew: true}},
		fakeRenewer{},
		fakeReloader{},
	)
	res, err := m.Run("/tmp/cert.pem", RotatorConfig{})
	if err != nil { t.Fatalf("unexpected err: %v", err) }
	if !res.Checked || !res.Renewed || !res.Reloaded { t.Fatalf("unexpected result: %+v", res) }
}

func TestLifecycle_RenewError(t *testing.T) {
	m := NewLifecycleManager(
		fakeWatcher{info: &CertInfo{ShouldRenew: true}},
		fakeRenewer{err: errors.New("boom")},
		fakeReloader{},
	)
	res, err := m.Run("/tmp/cert.pem", RotatorConfig{})
	if err == nil { t.Fatal("expected err") }
	if !res.Checked || res.Renewed || res.Reloaded { t.Fatalf("unexpected result: %+v", res) }
}

func TestLifecycle_ReloadError(t *testing.T) {
	m := NewLifecycleManager(
		fakeWatcher{info: &CertInfo{ShouldRenew: true}},
		fakeRenewer{},
		fakeReloader{err: errors.New("reload fail")},
	)
	res, err := m.Run("/tmp/cert.pem", RotatorConfig{})
	if err == nil { t.Fatal("expected err") }
	if !res.Checked || !res.Renewed || res.Reloaded { t.Fatalf("unexpected result: %+v", res) }
}

type countingInspector struct {
	calls atomic.Int32
}

func (c *countingInspector) CheckCert(string) (*CertInfo, error) {
	c.calls.Add(1)
	return &CertInfo{ShouldRenew: false}, nil
}

func TestLifecycle_RunAll(t *testing.T) {
	ci := &countingInspector{}
	m := NewLifecycleManager(ci, fakeRenewer{}, fakeReloader{})
	results, err := m.RunAll([]string{"/tmp/a.pem", "/tmp/b.pem"}, func(p string) RotatorConfig {
		return RotatorConfig{CertPath: p, RotationDays: 30}
	})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if ci.calls.Load() != 2 {
		t.Fatalf("expected 2 CheckCert calls, got %d", ci.calls.Load())
	}
}

func TestStartLifecycleLoop(t *testing.T) {
	ci := &countingInspector{}
	m := NewLifecycleManager(ci, fakeRenewer{}, fakeReloader{})
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		StartLifecycleLoop(ctx, m, []string{"/tmp/a.pem"}, nil, 10*time.Millisecond)
		close(done)
	}()

	deadline := time.Now().Add(500 * time.Millisecond)
	for ci.calls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done

	if ci.calls.Load() < 2 {
		t.Fatalf("expected at least 2 lifecycle runs, got %d", ci.calls.Load())
	}
}
