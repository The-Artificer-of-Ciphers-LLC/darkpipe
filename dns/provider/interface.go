// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package provider

import (
	"context"
	"fmt"
)

// ErrManualGuideRequired is returned when a domain's DNS provider cannot be
// auto-detected or has no automated provider, so manual DNS setup is required.
type ErrManualGuideRequired struct {
	Provider string
	Domain   string
}

func (e ErrManualGuideRequired) Error() string {
	return fmt.Sprintf("manual DNS guide required: provider=%s domain=%s", e.Provider, e.Domain)
}

// Capabilities describes the operations and record types supported by a ZoneClient.
type Capabilities struct {
	CanCreate bool
	CanUpdate bool
	CanList   bool
	CanDelete bool
	Types     map[string]bool
	// RecordSets is true when the provider stores every value of one name and
	// type as a single record set (as Route53 does), so an update replaces all
	// of those values at once and a create fails if the set already exists.
	RecordSets bool
}

// ZoneClient is a DNS provider client bound to a specific domain and zone ID.
type ZoneClient interface {
	// Domain returns the bound base domain for this zone client.
	Domain() string

	// ZoneID returns the resolved provider zone ID for the bound domain.
	ZoneID() string

	// Name returns the provider name (e.g., "cloudflare", "route53", "mock").
	Name() string

	// Capabilities returns the operations and record types supported by this client.
	Capabilities() Capabilities

	// CreateRecord creates a new DNS record in the bound zone.
	CreateRecord(ctx context.Context, rec Record) error

	// UpdateRecord updates an existing DNS record by ID in the bound zone.
	UpdateRecord(ctx context.Context, recordID string, rec Record) error

	// ListRecords lists DNS records matching the provided filter in the bound zone.
	ListRecords(ctx context.Context, filter RecordFilter) ([]Record, error)

	// DeleteRecord deletes a DNS record by ID in the bound zone.
	DeleteRecord(ctx context.Context, recordID string) error
}

// Resolver resolves a domain to a zone-bound ZoneClient.
type Resolver interface {
	Resolve(ctx context.Context, domain string) (ZoneClient, error)
}

// DNSProvider defines the legacy interface for DNS provider implementations.
// New code should prefer ZoneClient and Resolver.
type DNSProvider interface {
	// CreateRecord creates a new DNS record.
	CreateRecord(ctx context.Context, rec Record) error

	// UpdateRecord updates an existing DNS record by ID.
	UpdateRecord(ctx context.Context, recordID string, rec Record) error

	// ListRecords lists DNS records matching the provided filter.
	ListRecords(ctx context.Context, filter RecordFilter) ([]Record, error)

	// DeleteRecord deletes a DNS record by ID.
	DeleteRecord(ctx context.Context, recordID string) error

	// GetZoneID retrieves the zone ID for a given domain.
	GetZoneID(ctx context.Context, domain string) (string, error)

	// Name returns the provider name (e.g., "cloudflare", "route53", "unknown").
	Name() string
}

// Record represents a DNS record.
type Record struct {
	ID       string  // Provider-specific record ID
	Type     string  // Record type (TXT, MX, A, CNAME, etc.)
	Name     string  // Record name (e.g., "@", "www", "_dmarc")
	Content  string  // Record content/value
	TTL      int     // Time to live in seconds
	Priority *int    // Priority (for MX records, nil for others)
}

// RecordFilter specifies criteria for filtering DNS records.
type RecordFilter struct {
	Type string // Filter by record type (empty = all types)
	Name string // Filter by record name (empty = all names)
}
