// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 The Artificer of Ciphers, LLC

package setup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/darkpipe/darkpipe/dns/authtest"
	"github.com/darkpipe/darkpipe/dns/dkim"
	"github.com/darkpipe/darkpipe/dns/provider"
)

type mockValidator struct {
	gotDomain   string
	gotSelector string
	gotMailHost string
	res         *ValidateResult
	err         error
}

func (v *mockValidator) Validate(ctx context.Context, domain, relayIP, relayHostname, mailHostname, selector string) (*ValidateResult, error) {
	v.gotDomain = domain
	v.gotSelector = selector
	v.gotMailHost = mailHostname
	return v.res, v.err
}

func TestModule_Plan_GeneratesAndReusesKey(t *testing.T) {
	keyDir := t.TempDir()
	fixedNow := time.Date(2026, 2, 15, 12, 0, 0, 0, time.UTC)
	m := New(Dependencies{Now: func() time.Time { return fixedNow }})

	in := PlanInput{
		Domain:             "example.com",
		RelayHostname:      "mail.example.com",
		RelayIP:            "203.0.113.10",
		DKIMKeyDir:         keyDir,
		DKIMSelectorPrefix: "darkpipe",
		DKIMKeyBits:        2048,
		DMARCPolicy:        "none",
	}

	plan1, key1, err := m.Plan(context.Background(), in)
	if err != nil {
		t.Fatalf("first Plan failed: %v", err)
	}
	if plan1.Selector != "darkpipe-2026q1" {
		t.Fatalf("expected selector darkpipe-2026q1, got %q", plan1.Selector)
	}
	if key1 == nil {
		t.Fatal("expected non-nil private key")
	}

	plan2, key2, err := m.Plan(context.Background(), in)
	if err != nil {
		t.Fatalf("second Plan failed: %v", err)
	}
	if plan2.Selector != plan1.Selector || key2.D.Cmp(key1.D) != 0 {
		t.Fatal("expected second Plan to reuse existing keypair for same quarter")
	}
}

func TestModule_Apply_DryRunAndLive(t *testing.T) {
	keyDir := t.TempDir()
	fixedNow := time.Date(2026, 2, 15, 12, 0, 0, 0, time.UTC)
	client := &mockZoneClient{domain: "example.com", zoneID: "z1"}
	m := New(Dependencies{
		Resolver: mockResolver{client: client},
		Now:      func() time.Time { return fixedNow },
	})

	plan, _, err := m.Plan(context.Background(), PlanInput{
		Domain:        "example.com",
		RelayHostname: "mail.example.com",
		RelayIP:       "203.0.113.10",
		DKIMKeyDir:    keyDir,
	})
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}

	dryRes, err := m.Apply(context.Background(), plan, ApplyOptions{DryRun: true})
	if err != nil {
		t.Fatalf("DryRun Apply failed: %v", err)
	}
	if dryRes.Applied != 0 || dryRes.Skipped == 0 || len(client.created) != 0 {
		t.Fatalf("expected dry-run to skip all records without calling ZoneClient, got %+v (created=%d)", dryRes, len(client.created))
	}

	liveRes, err := m.Apply(context.Background(), plan, ApplyOptions{DryRun: false})
	if err != nil {
		t.Fatalf("Live Apply failed: %v", err)
	}
	if liveRes.Applied == 0 || len(client.created) != liveRes.Applied {
		t.Fatalf("expected live apply to create records, got applied=%d created=%d", liveRes.Applied, len(client.created))
	}
}

func TestModule_Validate_InjectsValidatorAndNow(t *testing.T) {
	mv := &mockValidator{res: &ValidateResult{AllPassed: true}}
	fixedNow := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	m := New(Dependencies{
		Validator: mv,
		Now:       func() time.Time { return fixedNow },
	})

	res, err := m.Validate(context.Background(), ValidateInput{
		Domain:        "example.com",
		RelayHostname: "mail.example.com",
		RelayIP:       "203.0.113.10",
	})
	if err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if !res.AllPassed {
		t.Fatal("expected AllPassed=true")
	}
	if mv.gotSelector != "darkpipe-2026q2" {
		t.Fatalf("expected selector darkpipe-2026q2, got %q", mv.gotSelector)
	}
}

func TestModule_RotateDKIM_CadenceAndForceAndApply(t *testing.T) {
	keyDir := t.TempDir()
	lastPath := filepath.Join(keyDir, ".last-rotation")
	q1Now := time.Date(2026, 2, 10, 10, 0, 0, 0, time.UTC)
	client := &mockZoneClient{domain: "example.com", zoneID: "z1"}

	m := New(Dependencies{
		Resolver: mockResolver{client: client},
		Now:      func() time.Time { return q1Now },
	})

	// First rotation (no .last-rotation file) succeeds and writes timestamp.
	rot1, err := m.RotateDKIM(context.Background(), RotateInput{
		Domain:           "example.com",
		DKIMKeyDir:       keyDir,
		LastRotationPath: lastPath,
		Apply:            true,
	})
	if err != nil {
		t.Fatalf("initial RotateDKIM failed: %v", err)
	}
	if rot1.OldSelector != "darkpipe-2026q1" || rot1.NewSelector != "darkpipe-2026q2" {
		t.Fatalf("unexpected selectors: old=%q new=%q", rot1.OldSelector, rot1.NewSelector)
	}
	if rot1.ApplyResult == nil || rot1.ApplyResult.Applied != 1 {
		t.Fatalf("expected ApplyResult with 1 applied record, got %+v", rot1.ApplyResult)
	}
	if _, err := dkim.LoadPrivateKey(filepath.Join(keyDir, rot1.NewSelector+".private.pem")); err != nil {
		t.Fatalf("expected rotated private key to be readable: %v", err)
	}
	data, err := os.ReadFile(lastPath)
	if err != nil {
		t.Fatalf("expected .last-rotation file to be written: %v", err)
	}
	if string(data) != q1Now.Format(time.RFC3339) {
		t.Fatalf("unexpected .last-rotation content: %q", string(data))
	}

	// Same quarter without Force returns ErrRotationNotDue.
	_, err = m.RotateDKIM(context.Background(), RotateInput{
		Domain:           "example.com",
		DKIMKeyDir:       keyDir,
		LastRotationPath: lastPath,
	})
	if !errors.Is(err, ErrRotationNotDue) {
		t.Fatalf("expected ErrRotationNotDue, got %v", err)
	}

	// Same quarter with Force succeeds.
	rotForce, err := m.RotateDKIM(context.Background(), RotateInput{
		Domain:           "example.com",
		DKIMKeyDir:       keyDir,
		LastRotationPath: lastPath,
		Force:            true,
	})
	if err != nil {
		t.Fatalf("forced RotateDKIM failed: %v", err)
	}
	if rotForce.NewSelector != "darkpipe-2026q2" {
		t.Fatalf("unexpected forced selector: %q", rotForce.NewSelector)
	}

	// Next quarter succeeds without Force.
	q2Now := time.Date(2026, 4, 2, 10, 0, 0, 0, time.UTC)
	mQ2 := New(Dependencies{Now: func() time.Time { return q2Now }})
	rotQ2, err := mQ2.RotateDKIM(context.Background(), RotateInput{
		Domain:           "example.com",
		DKIMKeyDir:       keyDir,
		LastRotationPath: lastPath,
	})
	if err != nil {
		t.Fatalf("next-quarter RotateDKIM failed: %v", err)
	}
	if rotQ2.OldSelector != "darkpipe-2026q2" || rotQ2.NewSelector != "darkpipe-2026q3" {
		t.Fatalf("unexpected Q2 selectors: old=%q new=%q", rotQ2.OldSelector, rotQ2.NewSelector)
	}
}

func TestModule_SendAuthTest_InjectsAuthTester(t *testing.T) {
	var captured authtest.TestEmailConfig
	m := New(Dependencies{
		AuthTester: AuthTesterFunc(func(ctx context.Context, cfg authtest.TestEmailConfig) error {
			captured = cfg
			return nil
		}),
	})

	err := m.SendAuthTest(context.Background(), AuthTestInput{
		Domain:        "example.com",
		RelayHostname: "mail.example.com",
		To:            "tester@example.org",
		Selector:      "darkpipe-2026q1",
	})
	if err != nil {
		t.Fatalf("SendAuthTest failed: %v", err)
	}
	if captured.From != "test@example.com" || captured.To != "tester@example.org" || captured.DKIMSelector != "darkpipe-2026q1" {
		t.Fatalf("unexpected TestEmailConfig: %+v", captured)
	}
}

var _ provider.ZoneClient = (*mockZoneClient)(nil)

func TestModule_Plan_SRVOnlyWithMailHostname(t *testing.T) {
	fixedNow := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	m := New(Dependencies{Now: func() time.Time { return fixedNow }})
	in := PlanInput{
		Domain:        "example.com",
		RelayHostname: "relay.example.com",
		RelayIP:       "203.0.113.10",
		DKIMKeyDir:    t.TempDir(),
		DKIMKeyBits:   2048,
		DMARCPolicy:   "none",
	}

	plan, _, err := m.Plan(context.Background(), in)
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if len(plan.Records.SRV) != 0 {
		t.Fatalf("expected no SRV records without a mail hostname, got %+v", plan.Records.SRV)
	}

	in.MailHostname = "imap.example.com"
	plan, _, err = m.Plan(context.Background(), in)
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if len(plan.Records.SRV) != 3 {
		t.Fatalf("expected 3 SRV records, got %+v", plan.Records.SRV)
	}
	for _, s := range plan.Records.SRV {
		if s.Target != "imap.example.com" && s.Target != "." {
			t.Fatalf("SRV %s.%s targets %q, want imap.example.com", s.Service, s.Proto, s.Target)
		}
	}
}

func TestModule_Validate_PassesMailHostname(t *testing.T) {
	mv := &mockValidator{res: &ValidateResult{AllPassed: true}}
	m := New(Dependencies{Validator: mv, Now: time.Now})
	if _, err := m.Validate(context.Background(), ValidateInput{
		Domain:        "example.com",
		RelayHostname: "relay.example.com",
		RelayIP:       "203.0.113.10",
		MailHostname:  "imap.example.com",
	}); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if mv.gotMailHost != "imap.example.com" {
		t.Fatalf("expected mail hostname to reach the validator, got %q", mv.gotMailHost)
	}
}
