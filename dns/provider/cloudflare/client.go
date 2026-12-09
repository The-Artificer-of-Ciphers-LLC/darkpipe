// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package cloudflare

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/cloudflare/cloudflare-go/v6"
	"github.com/cloudflare/cloudflare-go/v6/dns"
	"github.com/cloudflare/cloudflare-go/v6/option"
	"github.com/cloudflare/cloudflare-go/v6/zones"
	dnscfg "github.com/darkpipe/darkpipe/dns/config"
	"github.com/darkpipe/darkpipe/dns/provider"
)

// Compile-time interface checks
var (
	_ provider.DNSProvider = (*Client)(nil)
	_ provider.ZoneClient  = (*Client)(nil)
)

// Register the Cloudflare provider on package import
func init() {
	provider.RegisterZoneClient("cloudflare", func(ctx context.Context, domain string, cfg *dnscfg.DNSConfig) (provider.ZoneClient, error) {
		apiToken := os.Getenv("CLOUDFLARE_API_TOKEN")
		if apiToken == "" {
			return nil, fmt.Errorf("CLOUDFLARE_API_TOKEN environment variable is required for Cloudflare DNS provider")
		}
		if domain == "" && cfg != nil {
			domain = cfg.Domain
		}
		return NewZoneClient(ctx, apiToken, domain)
	})
}

// Client implements ZoneClient and DNSProvider for Cloudflare.
type Client struct {
	client *cloudflare.Client
	domain string
	zoneID string
}

// NewClient creates a new Cloudflare DNS provider client.
// apiToken should come from the CLOUDFLARE_API_TOKEN environment variable.
func NewClient(apiToken string) (*Client, error) {
	if apiToken == "" {
		return nil, fmt.Errorf("CLOUDFLARE_API_TOKEN is required")
	}

	client := cloudflare.NewClient(option.WithAPIToken(apiToken))

	return &Client{
		client: client,
	}, nil
}

// NewZoneClient creates a Cloudflare Client bound to domain and its resolved zone ID.
func NewZoneClient(ctx context.Context, apiToken, domain string) (*Client, error) {
	c, err := NewClient(apiToken)
	if err != nil {
		return nil, err
	}
	zoneID, err := c.GetZoneID(ctx, domain)
	if err != nil {
		return nil, err
	}
	c.domain = domain
	c.zoneID = zoneID
	return c, nil
}

// Domain returns the bound base domain.
func (c *Client) Domain() string {
	return c.domain
}

// ZoneID returns the bound Cloudflare zone ID.
func (c *Client) ZoneID() string {
	return c.zoneID
}

// Capabilities returns the supported operations and record types for Cloudflare.
func (c *Client) Capabilities() provider.Capabilities {
	return provider.Capabilities{
		CanCreate: true,
		CanUpdate: true,
		CanList:   true,
		CanDelete: false,
		Types: map[string]bool{
			"TXT":   true,
			"MX":    true,
			"CNAME": true,
			"A":     true,
			"SRV":   true,
		},
	}
}

func (c *Client) resolveZoneID(ctx context.Context, name string) (string, error) {
	if c.zoneID != "" {
		return c.zoneID, nil
	}
	return c.GetZoneID(ctx, extractDomain(name))
}

// GetZoneID retrieves the zone ID for a given domain.
func (c *Client) GetZoneID(ctx context.Context, domain string) (string, error) {
	// List zones with name filter
	zoneList, err := c.client.Zones.List(ctx, zones.ZoneListParams{
		Name: cloudflare.F(domain),
	})
	if err != nil {
		return "", fmt.Errorf("failed to list zones: %w", err)
	}

	// Get the first page of results
	if len(zoneList.Result) == 0 {
		return "", fmt.Errorf("zone not found for domain: %s", domain)
	}

	return zoneList.Result[0].ID, nil
}

// CreateRecord creates a new DNS record in the bound zone.
func (c *Client) CreateRecord(ctx context.Context, rec provider.Record) error {
	zoneID, err := c.resolveZoneID(ctx, rec.Name)
	if err != nil {
		return err
	}

	// Build DNS record params based on type
	var body dns.RecordNewParamsBodyUnion

	switch rec.Type {
	case "TXT":
		body = dns.TXTRecordParam{
			Name:    cloudflare.F(rec.Name),
			TTL:     cloudflare.F(dns.TTL(rec.TTL)),
			Type:    cloudflare.F(dns.TXTRecordTypeTXT),
			Content: cloudflare.F(rec.Content),
		}
	case "MX":
		priority := float64(10)
		if rec.Priority != nil {
			priority = float64(*rec.Priority)
		}
		body = dns.MXRecordParam{
			Name:     cloudflare.F(rec.Name),
			TTL:      cloudflare.F(dns.TTL(rec.TTL)),
			Type:     cloudflare.F(dns.MXRecordTypeMX),
			Content:  cloudflare.F(rec.Content),
			Priority: cloudflare.F(priority),
		}
	case "A":
		body = dns.ARecordParam{
			Name:    cloudflare.F(rec.Name),
			TTL:     cloudflare.F(dns.TTL(rec.TTL)),
			Type:    cloudflare.F(dns.ARecordTypeA),
			Content: cloudflare.F(rec.Content),
		}
	case "CNAME":
		body = dns.CNAMERecordParam{
			Name:    cloudflare.F(rec.Name),
			TTL:     cloudflare.F(dns.TTL(rec.TTL)),
			Type:    cloudflare.F(dns.CNAMERecordTypeCNAME),
			Content: cloudflare.F(rec.Content),
		}
	case "SRV":
		srv, err := srvParam(rec)
		if err != nil {
			return err
		}
		body = srv
	default:
		return fmt.Errorf("unsupported record type: %s", rec.Type)
	}

	params := dns.RecordNewParams{
		ZoneID: cloudflare.F(zoneID),
		Body:   body,
	}

	_, err = c.client.DNS.Records.New(ctx, params)
	if err != nil {
		return fmt.Errorf("failed to create DNS record: %w", err)
	}

	return nil
}

// UpdateRecord updates an existing DNS record.
func (c *Client) UpdateRecord(ctx context.Context, recordID string, rec provider.Record) error {
	zoneID, err := c.resolveZoneID(ctx, rec.Name)
	if err != nil {
		return err
	}

	// Build update params based on type
	var body dns.RecordUpdateParamsBodyUnion

	switch rec.Type {
	case "TXT":
		body = dns.TXTRecordParam{
			Name:    cloudflare.F(rec.Name),
			TTL:     cloudflare.F(dns.TTL(rec.TTL)),
			Type:    cloudflare.F(dns.TXTRecordTypeTXT),
			Content: cloudflare.F(rec.Content),
		}
	case "MX":
		priority := float64(10)
		if rec.Priority != nil {
			priority = float64(*rec.Priority)
		}
		body = dns.MXRecordParam{
			Name:     cloudflare.F(rec.Name),
			TTL:      cloudflare.F(dns.TTL(rec.TTL)),
			Type:     cloudflare.F(dns.MXRecordTypeMX),
			Content:  cloudflare.F(rec.Content),
			Priority: cloudflare.F(priority),
		}
	case "A":
		body = dns.ARecordParam{
			Name:    cloudflare.F(rec.Name),
			TTL:     cloudflare.F(dns.TTL(rec.TTL)),
			Type:    cloudflare.F(dns.ARecordTypeA),
			Content: cloudflare.F(rec.Content),
		}
	case "CNAME":
		body = dns.CNAMERecordParam{
			Name:    cloudflare.F(rec.Name),
			TTL:     cloudflare.F(dns.TTL(rec.TTL)),
			Type:    cloudflare.F(dns.CNAMERecordTypeCNAME),
			Content: cloudflare.F(rec.Content),
		}
	case "SRV":
		srv, err := srvParam(rec)
		if err != nil {
			return err
		}
		body = srv
	default:
		return fmt.Errorf("unsupported record type: %s", rec.Type)
	}

	params := dns.RecordUpdateParams{
		ZoneID: cloudflare.F(zoneID),
		Body:   body,
	}

	_, err = c.client.DNS.Records.Update(ctx, recordID, params)
	if err != nil {
		return fmt.Errorf("failed to update DNS record: %w", err)
	}

	return nil
}

// ListRecords lists DNS records matching the filter.
func (c *Client) ListRecords(ctx context.Context, filter provider.RecordFilter) ([]provider.Record, error) {
	zoneID, err := c.resolveZoneID(ctx, filter.Name)
	if err != nil {
		return nil, err
	}

	// Build list params
	params := dns.RecordListParams{
		ZoneID: cloudflare.F(zoneID),
	}

	// Add type filter
	if filter.Type != "" {
		params.Type = cloudflare.F(dns.RecordListParamsType(filter.Type))
	}

	// Note: Name filtering happens client-side as the API doesn't support exact name match in params

	// List records
	recordList, err := c.client.DNS.Records.List(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("failed to list DNS records: %w", err)
	}

	// Convert to provider.Record and apply name filter
	var records []provider.Record
	for _, cfRec := range recordList.Result {
		// Apply name filter if specified
		if filter.Name != "" && cfRec.Name != filter.Name {
			continue
		}

		rec := provider.Record{
			ID:      cfRec.ID,
			Type:    string(cfRec.Type),
			Name:    cfRec.Name,
			Content: cfRec.Content,
			TTL:     int(cfRec.TTL),
		}

		// Add priority for MX records
		if cfRec.Priority != 0 {
			priority := int(cfRec.Priority)
			rec.Priority = &priority
		}

		records = append(records, rec)
	}

	return records, nil
}

// DeleteRecord deletes a DNS record by ID.
func (c *Client) DeleteRecord(ctx context.Context, recordID string) error {
	// We need zone ID for the delete operation
	// This is a limitation - we'd need to store or look up the zone
	return fmt.Errorf("DeleteRecord requires zone ID - not yet implemented")
}

// Name returns the provider name.
func (c *Client) Name() string {
	return "cloudflare"
}

// extractDomain extracts the base domain from a record name.
// For "@" or "example.com", returns "example.com".
// For "www.example.com", returns "example.com".
func extractDomain(name string) string {
	// If name is "@", we need the domain from context (will need to be passed separately)
	// For now, return as-is
	if name == "@" || !strings.Contains(name, ".") {
		// This is a limitation - we need domain context
		// Caller should pass full domain, not "@"
		return name
	}

	// Split by dots and take last two parts (domain.tld)
	parts := strings.Split(name, ".")
	if len(parts) >= 2 {
		return strings.Join(parts[len(parts)-2:], ".")
	}

	return name
}

// srvParam builds a Cloudflare SRV record from content in the form
// "priority weight port target".
func srvParam(rec provider.Record) (dns.SRVRecordParam, error) {
	fields := strings.Fields(rec.Content)
	if len(fields) != 4 {
		return dns.SRVRecordParam{}, fmt.Errorf("invalid SRV content %q: want \"priority weight port target\"", rec.Content)
	}
	nums := make([]float64, 3)
	for i, f := range fields[:3] {
		n, err := strconv.ParseUint(f, 10, 16)
		if err != nil {
			return dns.SRVRecordParam{}, fmt.Errorf("invalid SRV content %q: %w", rec.Content, err)
		}
		nums[i] = float64(n)
	}
	target := fields[3]
	if target != "." {
		target = strings.TrimSuffix(target, ".")
	}
	return dns.SRVRecordParam{
		Name: cloudflare.F(rec.Name),
		TTL:  cloudflare.F(dns.TTL(rec.TTL)),
		Type: cloudflare.F(dns.SRVRecordTypeSRV),
		Data: cloudflare.F(dns.SRVRecordDataParam{
			Priority: cloudflare.F(nums[0]),
			Weight:   cloudflare.F(nums[1]),
			Port:     cloudflare.F(nums[2]),
			Target:   cloudflare.F(target),
		}),
	}, nil
}
