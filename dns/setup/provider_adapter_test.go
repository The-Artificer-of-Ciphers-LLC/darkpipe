// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package setup

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/darkpipe/darkpipe/dns/provider"
	"github.com/darkpipe/darkpipe/dns/records"
)

type mockZoneClient struct {
	updatedIDs []string
	domain     string
	zoneID     string
	name       string
	caps       provider.Capabilities
	list       []provider.Record
	errList    error
	errCreate  error
	errUpdate  error
	created    []provider.Record
	updated    []provider.Record
}

func (m *mockZoneClient) Domain() string {
	if m.domain != "" {
		return m.domain
	}
	return "example.com"
}

func (m *mockZoneClient) ZoneID() string {
	if m.zoneID != "" {
		return m.zoneID
	}
	return "z"
}

func (m *mockZoneClient) Name() string {
	if m.name != "" {
		return m.name
	}
	return "mock"
}

func (m *mockZoneClient) Capabilities() provider.Capabilities {
	if m.caps.Types != nil {
		return m.caps
	}
	return provider.Capabilities{
		CanCreate: true,
		CanUpdate: true,
		CanList:   true,
		Types:     map[string]bool{"TXT": true, "MX": true, "CNAME": true, "A": true, "SRV": false},
	}
}

func (m *mockZoneClient) CreateRecord(ctx context.Context, rec provider.Record) error {
	if m.errCreate != nil {
		return m.errCreate
	}
	m.created = append(m.created, rec)
	return nil
}

func (m *mockZoneClient) UpdateRecord(ctx context.Context, recordID string, rec provider.Record) error {
	if m.errUpdate != nil {
		return m.errUpdate
	}
	m.updated = append(m.updated, rec)
	m.updatedIDs = append(m.updatedIDs, recordID)
	return nil
}

func (m *mockZoneClient) ListRecords(ctx context.Context, filter provider.RecordFilter) ([]provider.Record, error) {
	if m.errList != nil {
		return nil, m.errList
	}
	return m.list, nil
}

func (m *mockZoneClient) DeleteRecord(ctx context.Context, recordID string) error { return nil }

type mockResolver struct {
	client provider.ZoneClient
	err    error
}

func (r mockResolver) Resolve(ctx context.Context, domain string) (provider.ZoneClient, error) {
	if r.err != nil {
		return nil, r.err
	}
	return r.client, nil
}

func newTestAdapter(inner provider.ZoneClient) *ProviderAdapter {
	return NewProviderAdapter(inner)
}

func TestApplyRecord_UnsupportedType(t *testing.T) {
	a := newTestAdapter(&mockZoneClient{})
	res := a.ApplyRecord(context.Background(), provider.Record{Type: "SRV", Name: "_imaps._tcp.example.com"})
	if res.Action != "skip" || res.ReasonCode != "unsupported_record_type" || res.Retryable {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestApplyRecord_ListFailureRetryable(t *testing.T) {
	a := newTestAdapter(&mockZoneClient{errList: errors.New("dns down")})
	res := a.ApplyRecord(context.Background(), provider.Record{Type: "TXT", Name: "example.com", Content: "v=spf1"})
	if res.Action != "fail" || res.ReasonCode != "list_failed" || !res.Retryable {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestApplyRecord_CreatePath(t *testing.T) {
	a := newTestAdapter(&mockZoneClient{list: []provider.Record{}})
	res := a.ApplyRecord(context.Background(), provider.Record{Type: "TXT", Name: "example.com", Content: "v=spf1"})
	if res.Action != "create" || res.ReasonCode != "created" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestApplyRecord_UpdateFailureRetryable(t *testing.T) {
	a := newTestAdapter(&mockZoneClient{list: []provider.Record{{ID: "1", Type: "TXT", Name: "example.com", Content: "v=spf1 ip4:198.51.100.1 -all"}}, errUpdate: errors.New("denied")})
	res := a.ApplyRecord(context.Background(), provider.Record{Type: "TXT", Name: "example.com", Content: "v=spf1 ip4:203.0.113.10 -all"})
	if res.Action != "fail" || res.ReasonCode != "update_failed" || !res.Retryable {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestDefaultRegistry_RegistersCoreProviders(t *testing.T) {
	reg := provider.DefaultRegistry()
	for _, want := range []string{"cloudflare", "route53"} {
		if _, ok := reg.Get(want); !ok {
			t.Fatalf("expected provider.DefaultRegistry() to register %q, got %v", want, reg.Providers())
		}
	}
}

func TestDefaultDependencies_WiresAllSeams(t *testing.T) {
	deps := DefaultDependencies()
	if deps.Resolver == nil {
		t.Fatal("expected DefaultDependencies().Resolver to be non-nil")
	}
	if deps.Validator == nil {
		t.Fatal("expected DefaultDependencies().Validator to be non-nil")
	}
	if deps.AuthTester == nil {
		t.Fatal("expected DefaultDependencies().AuthTester to be non-nil")
	}
	if deps.Now == nil {
		t.Fatal("expected DefaultDependencies().Now to be non-nil")
	}
}

func TestNewProviderAdapter_ZoneContextBound(t *testing.T) {
	client := &mockZoneClient{
		domain: "mail.example.com",
		zoneID: "zone-123",
		name:   "cloudflare",
	}
	a, err := NewProviderAdapterWithResolver(context.Background(), mockResolver{client: client}, "mail.example.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	ctx := a.Context()
	if ctx.Domain != "mail.example.com" || ctx.ZoneID != "zone-123" {
		t.Fatalf("expected zone-bound context, got %+v", ctx)
	}
	if !a.Capabilities().CanCreate || !a.Capabilities().Types["TXT"] || a.Capabilities().Types["SRV"] {
		t.Fatalf("unexpected capabilities: %+v", a.Capabilities())
	}
}

func TestNewProviderAdapterWithResolver_UnknownProviderReturnsManualGuide(t *testing.T) {
	r := mockResolver{err: ErrManualGuideRequired{Provider: "unknown", Domain: "example.com"}}
	_, err := NewProviderAdapterWithResolver(context.Background(), r, "example.com")
	var manualErr ErrManualGuideRequired
	if !errors.As(err, &manualErr) {
		t.Fatalf("expected ErrManualGuideRequired, got %v", err)
	}
	if manualErr.Domain != "example.com" {
		t.Fatalf("expected domain example.com, got %q", manualErr.Domain)
	}
}

func TestNewProviderAdapterWithResolver_PreservesNonManualErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{
			name: "missing cloudflare token",
			err:  errors.New("CLOUDFLARE_API_TOKEN environment variable is required for Cloudflare DNS provider"),
		},
		{
			name: "aws config error",
			err:  errors.New("failed to load AWS config: no credentials"),
		},
		{
			name: "dns detection error",
			err:  errors.New("failed to detect DNS provider: i/o timeout"),
		},
		{
			name: "unregistered provider error",
			err:  errors.New("provider cloudflare detected but not registered (import the provider package to register it)"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewProviderAdapterWithResolver(context.Background(), mockResolver{err: tc.err}, "example.com")
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			var manualErr ErrManualGuideRequired
			if errors.As(err, &manualErr) {
				t.Fatalf("did not expect ErrManualGuideRequired, got %v", err)
			}
			if !errors.Is(err, tc.err) {
				t.Fatalf("expected wrapped error %v, got %v", tc.err, err)
			}
			if !strings.Contains(err.Error(), "example.com") {
				t.Fatalf("expected domain context in error, got %v", err)
			}
		})
	}
}

func TestRecordApplyResult_JSONTags(t *testing.T) {
	res := RecordApplyResult{
		RecordType: "A",
		Name:       "mail.example.com",
		Action:     "create",
		ReasonCode: "created",
		Reason:     "ok",
		Retryable:  false,
	}
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}
	for _, key := range []string{"record_type", "name", "action", "reason_code", "reason", "retryable"} {
		if _, ok := m[key]; !ok {
			t.Fatalf("expected snake_case key %q in %s", key, string(b))
		}
	}
}

func TestFlattenRecords_IncludesARecord(t *testing.T) {
	plan := &Plan{
		Domain:        "example.com",
		RelayHostname: "mail.example.com",
		RelayIP:       "203.0.113.10",
		Records: records.AllRecords{
			Domain: "example.com",
			MX:     records.MXRecord{Domain: "example.com", Hostname: "mail.example.com", Priority: 10},
		},
	}
	recs := flattenRecords(plan)
	var foundA bool
	for _, r := range recs {
		if r.Type == "A" && r.Name == "mail.example.com" && r.Content == "203.0.113.10" {
			foundA = true
		}
	}
	if !foundA {
		t.Fatalf("expected A record mail.example.com -> 203.0.113.10 in flattened records: %+v", recs)
	}
}

func intPtr(i int) *int { return &i }

const spfRelay = "v=spf1 ip4:203.0.113.10 -all"

func TestApplyRecord_TXTKeepsOtherValues(t *testing.T) {
	m := &mockZoneClient{list: []provider.Record{
		{ID: "verify", Type: "TXT", Name: "example.com", Content: "site-verification=abc123"},
	}}
	res := newTestAdapter(m).ApplyRecord(context.Background(), provider.Record{Type: "TXT", Name: "example.com", Content: spfRelay})
	if res.Action != "create" {
		t.Fatalf("expected SPF to be created next to the verification record, got %+v", res)
	}
	if len(m.updated) != 0 {
		t.Fatalf("verification record must not be updated, got %+v", m.updated)
	}
}

func TestApplyRecord_TXTUpdatesOnlySameKind(t *testing.T) {
	m := &mockZoneClient{list: []provider.Record{
		{ID: "verify", Type: "TXT", Name: "example.com", Content: "site-verification=abc123"},
		{ID: "spf", Type: "TXT", Name: "example.com", Content: "\"v=spf1 ip4:198.51.100.1 -all\""},
	}}
	res := newTestAdapter(m).ApplyRecord(context.Background(), provider.Record{Type: "TXT", Name: "example.com", Content: spfRelay})
	if res.Action != "update" || len(m.updatedIDs) != 1 || m.updatedIDs[0] != "spf" {
		t.Fatalf("expected only the SPF record to be updated, got %+v ids=%v", res, m.updatedIDs)
	}
}

func TestApplyRecord_TXTUnchangedIsSkipped(t *testing.T) {
	m := &mockZoneClient{list: []provider.Record{
		{ID: "spf", Type: "TXT", Name: "example.com", Content: "\"" + spfRelay + "\""},
	}}
	res := newTestAdapter(m).ApplyRecord(context.Background(), provider.Record{Type: "TXT", Name: "example.com", Content: spfRelay})
	if res.Action != "skip" || res.ReasonCode != "unchanged" || len(m.updated)+len(m.created) != 0 {
		t.Fatalf("expected unchanged skip, got %+v", res)
	}
}

func TestApplyRecord_TXTDuplicateSPFIsConflict(t *testing.T) {
	m := &mockZoneClient{list: []provider.Record{
		{ID: "a", Type: "TXT", Name: "example.com", Content: "v=spf1 include:a.example -all"},
		{ID: "b", Type: "TXT", Name: "example.com", Content: "v=spf1 include:b.example -all"},
	}}
	res := newTestAdapter(m).ApplyRecord(context.Background(), provider.Record{Type: "TXT", Name: "example.com", Content: spfRelay})
	if res.Action != "skip" || res.ReasonCode != ReasonExistingRecordConflict || len(m.updated)+len(m.created) != 0 {
		t.Fatalf("expected conflict skip, got %+v", res)
	}
}

func TestApplyRecord_TXTRecordSetsWithOtherValuesIsConflict(t *testing.T) {
	m := &mockZoneClient{
		caps: provider.Capabilities{CanCreate: true, CanUpdate: true, CanList: true, RecordSets: true,
			Types: map[string]bool{"TXT": true, "MX": true, "CNAME": true, "A": true}},
		list: []provider.Record{
			{ID: "example.com:TXT", Type: "TXT", Name: "example.com", Content: "site-verification=abc123"},
			{ID: "example.com:TXT", Type: "TXT", Name: "example.com", Content: "v=spf1 ip4:198.51.100.1 -all"},
		},
	}
	res := newTestAdapter(m).ApplyRecord(context.Background(), provider.Record{Type: "TXT", Name: "example.com", Content: spfRelay})
	if res.Action != "skip" || res.ReasonCode != ReasonExistingRecordConflict || len(m.updated)+len(m.created) != 0 {
		t.Fatalf("expected conflict skip so the record set is not replaced, got %+v", res)
	}
}

func TestApplyRecord_MXElsewhereIsConflict(t *testing.T) {
	m := &mockZoneClient{list: []provider.Record{
		{ID: "r1", Type: "MX", Name: "example.com", Content: "route1.mx.example.net", Priority: intPtr(10)},
		{ID: "r2", Type: "MX", Name: "example.com", Content: "route2.mx.example.net", Priority: intPtr(20)},
	}}
	res := newTestAdapter(m).ApplyRecord(context.Background(), provider.Record{Type: "MX", Name: "example.com", Content: "relay.example.com", Priority: intPtr(10)})
	if res.Action != "skip" || res.ReasonCode != ReasonExistingRecordConflict || len(m.updated)+len(m.created) != 0 {
		t.Fatalf("expected conflict skip leaving existing MX alone, got %+v", res)
	}
	if !strings.Contains(res.Reason, "route1.mx.example.net") {
		t.Fatalf("expected reason to name the existing MX hosts, got %q", res.Reason)
	}
}

func TestApplyRecord_MXSameHostUpdatesPriority(t *testing.T) {
	m := &mockZoneClient{list: []provider.Record{
		{ID: "mx", Type: "MX", Name: "example.com", Content: "relay.example.com.", Priority: intPtr(20)},
	}}
	res := newTestAdapter(m).ApplyRecord(context.Background(), provider.Record{Type: "MX", Name: "example.com", Content: "relay.example.com", Priority: intPtr(10)})
	if res.Action != "update" || m.updatedIDs[0] != "mx" {
		t.Fatalf("expected priority update, got %+v", res)
	}
}

func TestApplyRecord_MXUnchangedIsSkipped(t *testing.T) {
	m := &mockZoneClient{list: []provider.Record{
		{ID: "mx", Type: "MX", Name: "example.com", Content: "Relay.Example.com.", Priority: intPtr(10)},
	}}
	res := newTestAdapter(m).ApplyRecord(context.Background(), provider.Record{Type: "MX", Name: "example.com", Content: "relay.example.com", Priority: intPtr(10)})
	if res.Action != "skip" || res.ReasonCode != "unchanged" {
		t.Fatalf("expected unchanged skip, got %+v", res)
	}
}

func TestApplyRecord_AUpdatesExisting(t *testing.T) {
	m := &mockZoneClient{list: []provider.Record{
		{ID: "a", Type: "A", Name: "relay.example.com", Content: "198.51.100.1"},
	}}
	res := newTestAdapter(m).ApplyRecord(context.Background(), provider.Record{Type: "A", Name: "relay.example.com", Content: "203.0.113.10"})
	if res.Action != "update" || m.updatedIDs[0] != "a" {
		t.Fatalf("expected A record update, got %+v", res)
	}
}

func TestTXTKind(t *testing.T) {
	cases := map[string]string{
		"v=spf1 -all":                      "spf1",
		"\"v=spf1 ip4:1.2.3.4\" \" -all\"": "spf1",
		"V=DMARC1; p=none":                 "dmarc1",
		"v=DKIM1; k=rsa; p=MIIB":           "dkim1",
		"v=spf10":                          "",
		"site-verification=abc":            "",
	}
	for in, want := range cases {
		if got := txtKind(in); got != want {
			t.Errorf("txtKind(%q) = %q, want %q", in, got, want)
		}
	}
}
