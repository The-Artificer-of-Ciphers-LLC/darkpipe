// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package route53

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/route53"
	"github.com/aws/aws-sdk-go-v2/service/route53/types"
	dnscfg "github.com/darkpipe/darkpipe/dns/config"
	"github.com/darkpipe/darkpipe/dns/provider"
)

// Compile-time interface check
var _ provider.ZoneClient = (*Client)(nil)

// Register the Route53 provider on package import
func init() {
	provider.RegisterZoneClient("route53", func(ctx context.Context, domain string, cfg *dnscfg.DNSConfig) (provider.ZoneClient, error) {
		if domain == "" && cfg != nil {
			domain = cfg.Domain
		}
		return NewZoneClient(ctx, domain)
	})
}

// Client implements ZoneClient for AWS Route53.
type Client struct {
	client *route53.Client
	domain string
	zoneID string
}

// NewClient creates a new Route53 DNS provider client.
// Credentials come from AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY, AWS_REGION env vars.
func NewClient(ctx context.Context) (*Client, error) {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to load AWS config: %w", err)
	}

	client := route53.NewFromConfig(cfg)

	return &Client{
		client: client,
	}, nil
}

// NewZoneClient creates a Route53 Client bound to domain and its resolved hosted zone ID.
func NewZoneClient(ctx context.Context, domain string) (*Client, error) {
	c, err := NewClient(ctx)
	if err != nil {
		return nil, err
	}
	return newZoneClientWithClient(ctx, c.client, domain)
}

func newZoneClientWithClient(ctx context.Context, client *route53.Client, domain string) (*Client, error) {
	c := &Client{
		client: client,
		domain: domain,
	}
	zoneID, err := c.GetZoneID(ctx, domain)
	if err != nil {
		return nil, err
	}
	c.zoneID = zoneID
	return c, nil
}

// Domain returns the bound base domain.
func (c *Client) Domain() string {
	return c.domain
}

// ZoneID returns the bound Route53 hosted zone ID.
func (c *Client) ZoneID() string {
	return c.zoneID
}

// Capabilities returns the supported operations and record types for Route53.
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
			"SRV":   false,
		},
		RecordSets: true,
	}
}

func (c *Client) requireZoneID() (string, error) {
	if c.zoneID == "" {
		return "", fmt.Errorf("route53 client is not bound to a zone; use NewZoneClient")
	}
	return c.zoneID, nil
}

// GetZoneID retrieves the hosted zone ID for a given domain.
func (c *Client) GetZoneID(ctx context.Context, domain string) (string, error) {
	// Ensure domain ends with a dot for Route53
	if !strings.HasSuffix(domain, ".") {
		domain += "."
	}

	// List hosted zones by name
	resp, err := c.client.ListHostedZonesByName(ctx, &route53.ListHostedZonesByNameInput{
		DNSName:  aws.String(domain),
		MaxItems: aws.Int32(1),
	})
	if err != nil {
		return "", fmt.Errorf("failed to list hosted zones: %w", err)
	}

	if len(resp.HostedZones) == 0 {
		return "", fmt.Errorf("hosted zone not found for domain: %s", domain)
	}

	if resp.HostedZones[0].Name == nil || *resp.HostedZones[0].Name != domain {
		return "", fmt.Errorf("hosted zone not found for domain: %s", domain)
	}

	// Strip leading "/" from hosted zone ID (Route53 returns "/hostedzone/Z123...")
	zoneID := *resp.HostedZones[0].Id
	zoneID = strings.TrimPrefix(zoneID, "/hostedzone/")

	return zoneID, nil
}

func (c *Client) changeRecord(ctx context.Context, action types.ChangeAction, rec provider.Record, opName string) error {
	zoneID, err := c.requireZoneID()
	if err != nil {
		return err
	}

	// Build record name (Route53 requires FQDN with trailing dot)
	recordName := rec.Name
	if !strings.HasSuffix(recordName, ".") {
		recordName += "."
	}

	changeBatch := &types.ChangeBatch{
		Changes: []types.Change{
			{
				Action: action,
				ResourceRecordSet: &types.ResourceRecordSet{
					Name:            aws.String(recordName),
					Type:            types.RRType(rec.Type),
					TTL:             aws.Int64(int64(rec.TTL)),
					ResourceRecords: buildResourceRecord(rec),
				},
			},
		},
	}

	_, err = c.client.ChangeResourceRecordSets(ctx, &route53.ChangeResourceRecordSetsInput{
		HostedZoneId: aws.String(zoneID),
		ChangeBatch:  changeBatch,
	})
	if err != nil {
		return fmt.Errorf("failed to %s DNS record: %w", opName, err)
	}

	return nil
}

// CreateRecord creates a new DNS record in the bound zone.
func (c *Client) CreateRecord(ctx context.Context, rec provider.Record) error {
	return c.changeRecord(ctx, types.ChangeActionCreate, rec, "create")
}

// UpdateRecord updates an existing DNS record using UPSERT.
// Route53 doesn't use record IDs - it identifies records by name+type.
func (c *Client) UpdateRecord(ctx context.Context, recordID string, rec provider.Record) error {
	// Note: recordID is ignored in Route53 - we use name+type for identification
	return c.changeRecord(ctx, types.ChangeActionUpsert, rec, "update")
}

// ListRecords lists DNS records matching the filter.
func (c *Client) ListRecords(ctx context.Context, filter provider.RecordFilter) ([]provider.Record, error) {
	zoneID, err := c.requireZoneID()
	if err != nil {
		return nil, err
	}

	// List all resource record sets for the zone
	resp, err := c.client.ListResourceRecordSets(ctx, &route53.ListResourceRecordSetsInput{
		HostedZoneId: aws.String(zoneID),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list resource record sets: %w", err)
	}

	// Filter and convert records
	var records []provider.Record
	for _, rrset := range resp.ResourceRecordSets {
		// Apply type filter
		if filter.Type != "" && string(rrset.Type) != filter.Type {
			continue
		}

		// Apply name filter
		recordName := strings.TrimSuffix(aws.ToString(rrset.Name), ".")
		if filter.Name != "" && recordName != filter.Name {
			continue
		}

		var ttl int
		if rrset.TTL != nil {
			ttl = int(*rrset.TTL)
		}

		// Convert resource records
		for _, rr := range rrset.ResourceRecords {
			content, priority := parseRecordValue(aws.ToString(rr.Value), string(rrset.Type))
			rec := provider.Record{
				ID:       recordName + ":" + string(rrset.Type), // Composite ID
				Type:     string(rrset.Type),
				Name:     recordName,
				Content:  content,
				TTL:      ttl,
				Priority: priority,
			}

			records = append(records, rec)
		}
	}

	return records, nil
}

// DeleteRecord deletes a DNS record.
// Route53 requires full record details, not just ID.
func (c *Client) DeleteRecord(ctx context.Context, recordID string) error {
	// Route53 requires name+type+value for deletion
	// This is a limitation of the current interface design
	return fmt.Errorf("DeleteRecord not fully implemented - Route53 requires full record details")
}

// Name returns the provider name.
func (c *Client) Name() string {
	return "route53"
}

// buildResourceRecord builds a Route53 ResourceRecord from a provider.Record.
// TXT records require special quoting.
func buildResourceRecord(rec provider.Record) []types.ResourceRecord {
	value := rec.Content

	// Route53 requires TXT record values wrapped in extra quotes
	if rec.Type == "TXT" && !strings.HasPrefix(value, "\"") {
		value = fmt.Sprintf("\"%s\"", value)
	}

	// MX records need priority in the value field
	if rec.Type == "MX" && rec.Priority != nil {
		value = fmt.Sprintf("%d %s", *rec.Priority, rec.Content)
	}

	return []types.ResourceRecord{
		{
			Value: aws.String(value),
		},
	}
}

// parseRecordValue extracts content and optional MX priority from a Route53 value.
func parseRecordValue(value string, recordType string) (string, *int) {
	if recordType == "TXT" {
		return strings.Trim(value, "\""), nil
	}

	if recordType == "MX" {
		parts := strings.Fields(value)
		if len(parts) >= 2 {
			if p, err := strconv.Atoi(parts[0]); err == nil {
				return parts[1], &p
			}
			return parts[1], nil
		}
	}

	return value, nil
}

// extractContent extracts the content from a Route53 value.
// Removes extra quotes from TXT records and priority from MX records.
func extractContent(value string, recordType string) string {
	content, _ := parseRecordValue(value, recordType)
	return content
}
