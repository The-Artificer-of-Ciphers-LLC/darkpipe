// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package provider

import (
	"context"
	"errors"
	"testing"

	"github.com/darkpipe/darkpipe/dns/config"
)

func staticLookup(hosts []string, err error) NSLookup {
	return NSLookupFunc(func(ctx context.Context, domain string) ([]string, error) {
		return hosts, err
	})
}

func TestDetectProvider_Cloudflare(t *testing.T) {
	ctx := context.Background()
	p, err := DetectProviderWithLookup(ctx, "cloudflare.com", staticLookup([]string{"ns1.cloudflare.com.", "ns2.cloudflare.com."}, nil))
	if err != nil {
		t.Fatalf("DetectProviderWithLookup failed: %v", err)
	}
	if p != "cloudflare" {
		t.Errorf("Expected provider 'cloudflare', got '%s'", p)
	}
}

func TestDetectProvider_Route53(t *testing.T) {
	ctx := context.Background()
	p, err := DetectProviderWithLookup(ctx, "aws.amazon.com", staticLookup([]string{"ns-123.awsdns-12.com.", "ns-456.awsdns-34.net."}, nil))
	if err != nil {
		t.Fatalf("DetectProviderWithLookup failed: %v", err)
	}
	if p != "route53" {
		t.Errorf("Expected provider 'route53', got '%s'", p)
	}
}

func TestDetectProvider_Unknown(t *testing.T) {
	ctx := context.Background()
	p, err := DetectProviderWithLookup(ctx, "google.com", staticLookup([]string{"ns1.google.com."}, nil))
	if err != nil {
		t.Fatalf("DetectProviderWithLookup failed: %v", err)
	}
	if p != "unknown" {
		t.Errorf("Expected provider 'unknown', got '%s'", p)
	}
}

func TestDetectProvider_EmptyNS(t *testing.T) {
	ctx := context.Background()
	p, err := DetectProviderWithLookup(ctx, "thisisnotarealdomainthatexists12345.com", staticLookup(nil, nil))
	if err != nil {
		t.Fatalf("DetectProviderWithLookup failed: %v", err)
	}
	if p != "unknown" {
		t.Errorf("Expected provider 'unknown' for empty NS, got '%s'", p)
	}
}

func TestDetectProvider_LookupError(t *testing.T) {
	ctx := context.Background()
	_, err := DetectProviderWithLookup(ctx, "example.com", staticLookup(nil, errors.New("dns unreachable")))
	if err == nil {
		t.Fatal("Expected error when NS lookup fails")
	}
}

func TestDetectionResolver_UnknownReturnsManualGuideError(t *testing.T) {
	ctx := context.Background()
	r := NewDetectionResolver(NewRegistry(), staticLookup([]string{"ns1.google.com."}, nil), nil)
	zc, err := r.Resolve(ctx, "google.com")
	if zc != nil {
		t.Errorf("Expected nil ZoneClient for unknown provider, got %v", zc)
	}
	var manualErr ErrManualGuideRequired
	if !errors.As(err, &manualErr) {
		t.Fatalf("Expected ErrManualGuideRequired, got %v", err)
	}
	if manualErr.Domain != "google.com" || manualErr.Provider != "unknown" {
		t.Errorf("Unexpected ErrManualGuideRequired fields: %+v", manualErr)
	}
}

func TestDetectionResolver_NotRegistered(t *testing.T) {
	ctx := context.Background()
	reg := NewRegistry()
	r := NewDetectionResolver(reg, staticLookup([]string{"ns1.cloudflare.com."}, nil), nil)
	_, err := r.Resolve(ctx, "cloudflare.com")
	if err == nil {
		t.Fatal("Expected error for unregistered provider")
	}
	if !contains(err.Error(), "not registered") {
		t.Errorf("Expected 'not registered' error, got: %s", err.Error())
	}
}

func TestDetectionResolver_ConfigServersFallback(t *testing.T) {
	cfg := &config.DNSConfig{
		Domain:     "example.com",
		DNSServers: []string{"1.1.1.1:53"},
	}
	r := NewDetectionResolver(NewRegistry(), nil, cfg)
	if r.Config != cfg {
		t.Fatalf("Expected Config to be wired on DetectionResolver")
	}
	l, ok := r.Lookup.(miekgNSLookup)
	if !ok || len(l.servers) != 1 || l.servers[0] != "1.1.1.1:53" {
		t.Fatalf("Expected miekgNSLookup to receive cfg.DNSServers, got %#v", r.Lookup)
	}
}

// Helper function to check if a string contains a substring
func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > len(substr) && findSubstring(s, substr))
}

func findSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
