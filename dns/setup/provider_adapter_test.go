package setup

import (
	"context"
	"errors"
	"go/build"
	"slices"
	"strings"
	"testing"

	"github.com/darkpipe/darkpipe/dns/config"
	"github.com/darkpipe/darkpipe/dns/provider"
)

type mockDNSProvider struct {
	list   []provider.Record
	errList error
	errCreate error
	errUpdate error
}

func (m *mockDNSProvider) CreateRecord(ctx context.Context, rec provider.Record) error { return m.errCreate }
func (m *mockDNSProvider) UpdateRecord(ctx context.Context, recordID string, rec provider.Record) error { return m.errUpdate }
func (m *mockDNSProvider) ListRecords(ctx context.Context, filter provider.RecordFilter) ([]provider.Record, error) {
	if m.errList != nil { return nil, m.errList }
	return m.list, nil
}
func (m *mockDNSProvider) DeleteRecord(ctx context.Context, recordID string) error { return nil }
func (m *mockDNSProvider) GetZoneID(ctx context.Context, domain string) (string, error) { return "z", nil }
func (m *mockDNSProvider) Name() string { return "mock" }

func newTestAdapter(inner provider.DNSProvider) *ProviderAdapter {
	return &ProviderAdapter{
		inner: inner,
		ctx: ProviderContext{Domain: "example.com", ZoneID: "z"},
		caps: ProviderCapabilities{
			CanCreate: true, CanUpdate: true, CanList: true,
			Types: map[string]bool{"TXT": true, "MX": true, "CNAME": true, "A": true, "SRV": false},
		},
	}
}

func TestApplyRecord_UnsupportedType(t *testing.T) {
	a := newTestAdapter(&mockDNSProvider{})
	res := a.ApplyRecord(context.Background(), provider.Record{Type: "SRV", Name: "_imaps._tcp.example.com"})
	if res.Action != "skip" || res.ReasonCode != "unsupported_record_type" || res.Retryable {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestApplyRecord_ListFailureRetryable(t *testing.T) {
	a := newTestAdapter(&mockDNSProvider{errList: errors.New("dns down")})
	res := a.ApplyRecord(context.Background(), provider.Record{Type: "TXT", Name: "example.com", Content: "v=spf1"})
	if res.Action != "fail" || res.ReasonCode != "list_failed" || !res.Retryable {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestApplyRecord_CreatePath(t *testing.T) {
	a := newTestAdapter(&mockDNSProvider{list: []provider.Record{}})
	res := a.ApplyRecord(context.Background(), provider.Record{Type: "TXT", Name: "example.com", Content: "v=spf1"})
	if res.Action != "create" || res.ReasonCode != "created" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestApplyRecord_UpdateFailureRetryable(t *testing.T) {
	a := newTestAdapter(&mockDNSProvider{list: []provider.Record{{ID: "1", Type: "TXT", Name: "example.com", Content: "old"}}, errUpdate: errors.New("denied")})
	res := a.ApplyRecord(context.Background(), provider.Record{Type: "TXT", Name: "example.com", Content: "new"})
	if res.Action != "fail" || res.ReasonCode != "update_failed" || !res.Retryable {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestSetupImportsProviderPackages(t *testing.T) {
	pkg, err := build.ImportDir(".", 0)
	if err != nil {
		t.Fatalf("failed to inspect setup package imports: %v", err)
	}
	for _, want := range []string{
		"github.com/darkpipe/darkpipe/dns/provider/cloudflare",
		"github.com/darkpipe/darkpipe/dns/provider/route53",
	} {
		if !slices.Contains(pkg.Imports, want) {
			t.Fatalf("expected setup package to import %s for provider init() registration, got %v", want, pkg.Imports)
		}
	}
}

func TestNewProviderAdapter_UnknownProviderReturnsManualGuide(t *testing.T) {
	orig := newProviderFromDetection
	t.Cleanup(func() { newProviderFromDetection = orig })

	cases := []struct {
		name string
		err  error
	}{
		{
			name: "detector unknown message",
			err:  errors.New("DNS provider could not be detected for domain example.com. Please add DNS records manually using the generated guide"),
		},
		{
			name: "manual DNS guide message",
			err:  errors.New("manual DNS guide required"),
		},
		{
			name: "typed manual guide error",
			err:  ErrManualGuideRequired{Provider: "unknown", Domain: "example.com"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			newProviderFromDetection = func(ctx context.Context, domain string, cfg *config.DNSConfig) (provider.DNSProvider, error) {
				return nil, tc.err
			}
			_, err := NewProviderAdapter(context.Background(), "example.com")
			var manualErr ErrManualGuideRequired
			if !errors.As(err, &manualErr) {
				t.Fatalf("expected ErrManualGuideRequired, got %v", err)
			}
			if manualErr.Domain != "example.com" {
				t.Fatalf("expected domain example.com, got %q", manualErr.Domain)
			}
		})
	}
}

func TestNewProviderAdapter_PreservesNonManualErrors(t *testing.T) {
	orig := newProviderFromDetection
	t.Cleanup(func() { newProviderFromDetection = orig })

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
			newProviderFromDetection = func(ctx context.Context, domain string, cfg *config.DNSConfig) (provider.DNSProvider, error) {
				return nil, tc.err
			}
			_, err := NewProviderAdapter(context.Background(), "example.com")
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
