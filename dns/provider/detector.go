// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package provider

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/darkpipe/darkpipe/dns/config"
	"github.com/miekg/dns"
)

// NSLookup queries NS hostnames for a domain.
type NSLookup interface {
	LookupNS(ctx context.Context, domain string) ([]string, error)
}

// NSLookupFunc adapts a function to NSLookup.
type NSLookupFunc func(ctx context.Context, domain string) ([]string, error)

// LookupNS implements NSLookup.
func (f NSLookupFunc) LookupNS(ctx context.Context, domain string) ([]string, error) {
	return f(ctx, domain)
}

type miekgNSLookup struct {
	servers []string
}

func (l miekgNSLookup) LookupNS(ctx context.Context, domain string) ([]string, error) {
	servers := l.servers
	if len(servers) == 0 {
		servers = []string{"8.8.8.8:53"}
	}

	c := &dns.Client{}
	m := &dns.Msg{}
	m.SetQuestion(dns.Fqdn(domain), dns.TypeNS)

	var lastErr error
	for _, server := range servers {
		r, _, err := c.ExchangeContext(ctx, m, server)
		if err != nil {
			lastErr = err
			continue
		}
		var hosts []string
		for _, ans := range r.Answer {
			if ns, ok := ans.(*dns.NS); ok {
				hosts = append(hosts, ns.Ns)
			}
		}
		return hosts, nil
	}
	return nil, fmt.Errorf("failed to query NS records for %s: %w", domain, lastErr)
}

// DetectProviderWithLookup auto-detects the DNS provider for a domain using the supplied NSLookup.
// Returns provider name ("cloudflare", "route53", or "unknown").
func DetectProviderWithLookup(ctx context.Context, domain string, lookup NSLookup) (string, error) {
	if lookup == nil {
		lookup = miekgNSLookup{}
	}

	hosts, err := lookup.LookupNS(ctx, domain)
	if err != nil {
		return "", fmt.Errorf("failed to query NS records for %s: %w", domain, err)
	}

	if len(hosts) == 0 {
		return "unknown", nil
	}

	for _, host := range hosts {
		nsHost := strings.ToLower(host)
		if strings.Contains(nsHost, "cloudflare.com") {
			return "cloudflare", nil
		}
		if strings.Contains(nsHost, "awsdns") {
			return "route53", nil
		}
	}

	return "unknown", nil
}

// DetectProvider auto-detects the DNS provider for a domain by querying NS records.
// Returns provider name ("cloudflare", "route53", or "unknown").
func DetectProvider(ctx context.Context, domain string) (string, error) {
	return DetectProviderWithLookup(ctx, domain, nil)
}

// ZoneClientFactory creates a zone-bound ZoneClient for a domain.
type ZoneClientFactory func(ctx context.Context, domain string, cfg *config.DNSConfig) (ZoneClient, error)

// Registry holds registered ZoneClient factories keyed by provider name.
type Registry struct {
	mu        sync.RWMutex
	factories map[string]ZoneClientFactory
}

// NewRegistry creates an empty provider Registry.
func NewRegistry() *Registry {
	return &Registry{
		factories: make(map[string]ZoneClientFactory),
	}
}

// Register registers a ZoneClientFactory for a provider name.
func (r *Registry) Register(name string, factory ZoneClientFactory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.factories[name] = factory
}

// Get retrieves a registered ZoneClientFactory by provider name.
func (r *Registry) Get(name string) (ZoneClientFactory, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	f, ok := r.factories[name]
	return f, ok
}

// Providers returns all registered provider names.
func (r *Registry) Providers() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.factories))
	for name := range r.factories {
		names = append(names, name)
	}
	return names
}

var defaultRegistry = NewRegistry()

// DefaultRegistry returns the global provider registry populated by package init().
func DefaultRegistry() *Registry {
	return defaultRegistry
}

// RegisterZoneClient registers a ZoneClientFactory in the default registry.
func RegisterZoneClient(name string, factory ZoneClientFactory) {
	defaultRegistry.Register(name, factory)
}

// DetectionResolver resolves a domain to a ZoneClient by detecting its NS provider
// and looking up the corresponding factory in Registry.
type DetectionResolver struct {
	Registry *Registry
	Lookup   NSLookup
	Config   *config.DNSConfig
}

// NewDetectionResolver constructs a DetectionResolver with explicit dependencies.
func NewDetectionResolver(registry *Registry, lookup NSLookup, cfg *config.DNSConfig) *DetectionResolver {
	if registry == nil {
		registry = DefaultRegistry()
	}
	if lookup == nil {
		var servers []string
		if cfg != nil {
			servers = cfg.DNSServers
		}
		lookup = miekgNSLookup{servers: servers}
	}
	return &DetectionResolver{
		Registry: registry,
		Lookup:   lookup,
		Config:   cfg,
	}
}

// Resolve detects the DNS provider for domain and returns a bound ZoneClient.
func (r *DetectionResolver) Resolve(ctx context.Context, domain string) (ZoneClient, error) {
	providerName, err := DetectProviderWithLookup(ctx, domain, r.Lookup)
	if err != nil {
		return nil, fmt.Errorf("failed to detect DNS provider: %w", err)
	}

	if providerName == "unknown" {
		return nil, ErrManualGuideRequired{Provider: "unknown", Domain: domain}
	}

	reg := r.Registry
	if reg == nil {
		reg = DefaultRegistry()
	}

	factory, ok := reg.Get(providerName)
	if !ok {
		return nil, fmt.Errorf("provider %s detected but not registered (import the provider package to register it)", providerName)
	}

	return factory(ctx, domain, r.Config)
}

// ProviderFactory is a legacy function that creates a DNS provider.
type ProviderFactory func(ctx context.Context) (DNSProvider, error)

// Global legacy provider registry
var providerRegistry = make(map[string]ProviderFactory)

// RegisterProvider registers a legacy provider factory for a given provider name.
func RegisterProvider(name string, factory ProviderFactory) {
	providerRegistry[name] = factory
}

// NewProviderFromDetection creates a DNS provider based on auto-detection.
func NewProviderFromDetection(ctx context.Context, domain string, cfg *config.DNSConfig) (DNSProvider, error) {
	zc, err := NewDetectionResolver(DefaultRegistry(), nil, cfg).Resolve(ctx, domain)
	if err != nil {
		return nil, err
	}
	if p, ok := zc.(DNSProvider); ok {
		return p, nil
	}
	return nil, fmt.Errorf("resolved ZoneClient for %s does not implement legacy DNSProvider", domain)
}
