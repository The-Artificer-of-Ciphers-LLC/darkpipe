// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/cloudflare/cloudflare-go/v6"
	"github.com/cloudflare/cloudflare-go/v6/option"
	"github.com/darkpipe/darkpipe/dns/provider"
)

// Test compile-time interface compliance
func TestClient_ImplementsZoneClient(t *testing.T) {
	var _ provider.ZoneClient = (*Client)(nil)
}

func TestNewClient_RequiresAPIToken(t *testing.T) {
	// Test that empty API token returns error
	_, err := NewClient("")
	if err == nil {
		t.Error("Expected error when API token is empty")
	}

	expectedMsg := "CLOUDFLARE_API_TOKEN is required"
	if err != nil && err.Error() != expectedMsg {
		t.Errorf("Expected error message '%s', got '%s'", expectedMsg, err.Error())
	}
}

func TestNewClient_Success(t *testing.T) {
	// Test that non-empty API token creates client
	client, err := NewClient("test-api-token")
	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	if client == nil {
		t.Error("Expected non-nil client")
	}

	if client.Name() != "cloudflare" {
		t.Errorf("Expected provider name 'cloudflare', got '%s'", client.Name())
	}
}

func TestUnboundClient_RequiresZone(t *testing.T) {
	c, err := NewClient("test-api-token")
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	ctx := context.Background()
	if err := c.CreateRecord(ctx, provider.Record{Type: "TXT", Name: "example.com", Content: "v=spf1 -all", TTL: 300}); err == nil {
		t.Fatal("expected CreateRecord on unbound client to fail")
	}
	if err := c.UpdateRecord(ctx, "rec-1", provider.Record{Type: "TXT", Name: "example.com", Content: "v=spf1 -all", TTL: 300}); err == nil {
		t.Fatal("expected UpdateRecord on unbound client to fail")
	}
	if _, err := c.ListRecords(ctx, provider.RecordFilter{Type: "TXT", Name: "example.com"}); err == nil {
		t.Fatal("expected ListRecords on unbound client to fail")
	}
}

// Note: Full integration tests would require actual Cloudflare API credentials
// and a test domain. These tests verify the structure and interface compliance.
// Real API testing should be done in a separate integration test suite.

func TestClient_Name(t *testing.T) {
	client := &Client{}
	if client.Name() != "cloudflare" {
		t.Errorf("Expected name 'cloudflare', got '%s'", client.Name())
	}
}

// Mock-based tests for SPF duplicate detection would go here
// For now, we verify the logic structure is sound by reviewing the code

func TestSRVParam(t *testing.T) {
	p, err := srvParam(provider.Record{Type: "SRV", Name: "_imaps._tcp.example.com", Content: "0 1 993 imap.example.com.", TTL: 300})
	if err != nil {
		t.Fatalf("srvParam failed: %v", err)
	}
	d := p.Data.Value
	if d.Priority.Value != 0 || d.Weight.Value != 1 || d.Port.Value != 993 || d.Target.Value != "imap.example.com" {
		t.Fatalf("unexpected SRV data: %+v", d)
	}
	if p.Name.Value != "_imaps._tcp.example.com" || p.Type.Value != "SRV" {
		t.Fatalf("unexpected SRV record: %+v", p)
	}

	p, err = srvParam(provider.Record{Type: "SRV", Name: "_imap._tcp.example.com", Content: "10 0 143 .", TTL: 300})
	if err != nil {
		t.Fatalf("srvParam failed: %v", err)
	}
	if p.Data.Value.Target.Value != "." {
		t.Fatalf("expected the null target to stay \".\", got %q", p.Data.Value.Target.Value)
	}

	for _, bad := range []string{"0 1 993", "0 1 99999 x.example.com", "a 1 993 x.example.com"} {
		if _, err := srvParam(provider.Record{Type: "SRV", Content: bad}); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestCapabilities_SupportsSRV(t *testing.T) {
	if !(&Client{}).Capabilities().Types["SRV"] {
		t.Fatal("expected Cloudflare client to support SRV records")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type stubCFRecord struct {
	ID       string  `json:"id"`
	Type     string  `json:"type"`
	Name     string  `json:"name"`
	Content  string  `json:"content"`
	TTL      float64 `json:"ttl"`
	Priority float64 `json:"priority,omitempty"`
}

func TestZoneClient_Contract(t *testing.T) {
	ctx := context.Background()
	store := map[string]stubCFRecord{}
	nextID := 0

	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		jsonResp := func(status int, payload any) (*http.Response, error) {
			b, err := json.Marshal(payload)
			if err != nil {
				return nil, err
			}
			return &http.Response{
				StatusCode: status,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(b)),
			}, nil
		}

		path := req.URL.Path
		switch {
		case req.Method == http.MethodGet && strings.HasSuffix(path, "/zones"):
			if got := req.URL.Query().Get("name"); got != "mail.example.co.uk" {
				t.Fatalf("expected zone lookup for mail.example.co.uk, got %q", got)
			}
			return jsonResp(http.StatusOK, map[string]any{
				"success":  true,
				"errors":   []any{},
				"messages": []any{},
				"result":   []map[string]any{{"id": "cf-zone-1", "name": "mail.example.co.uk"}},
				"result_info": map[string]any{
					"page": 1, "per_page": 20, "count": 1, "total_count": 1,
				},
			})

		case req.Method == http.MethodPost && strings.HasSuffix(path, "/zones/cf-zone-1/dns_records"):
			var in stubCFRecord
			if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
				t.Fatalf("decode create body: %v", err)
			}
			nextID++
			in.ID = "rec-" + string(rune('0'+nextID))
			store[in.ID] = in
			return jsonResp(http.StatusOK, map[string]any{
				"success": true, "errors": []any{}, "messages": []any{}, "result": in,
			})

		case (req.Method == http.MethodPatch || req.Method == http.MethodPut) && strings.Contains(path, "/zones/cf-zone-1/dns_records/"):
			id := path[strings.LastIndex(path, "/")+1:]
			var in stubCFRecord
			if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
				t.Fatalf("decode update body: %v", err)
			}
			in.ID = id
			store[id] = in
			return jsonResp(http.StatusOK, map[string]any{
				"success": true, "errors": []any{}, "messages": []any{}, "result": in,
			})

		case req.Method == http.MethodGet && strings.HasSuffix(path, "/zones/cf-zone-1/dns_records"):
			typeFilter := req.URL.Query().Get("type")
			var results []stubCFRecord
			for _, rec := range store {
				if typeFilter != "" && rec.Type != typeFilter {
					continue
				}
				results = append(results, rec)
			}
			return jsonResp(http.StatusOK, map[string]any{
				"success":  true,
				"errors":   []any{},
				"messages": []any{},
				"result":   results,
				"result_info": map[string]any{
					"page": 1, "per_page": 20, "count": len(results), "total_count": len(results),
				},
			})

		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	cfClient := cloudflare.NewClient(
		option.WithAPIToken("test-token"),
		option.WithHTTPClient(&http.Client{Transport: transport}),
	)
	zc, err := newZoneClientWithClient(ctx, cfClient, "mail.example.co.uk")
	if err != nil {
		t.Fatalf("newZoneClientWithClient failed: %v", err)
	}
	if zc.Domain() != "mail.example.co.uk" || zc.ZoneID() != "cf-zone-1" {
		t.Fatalf("unexpected zone binding: domain=%q zoneID=%q", zc.Domain(), zc.ZoneID())
	}

	p10 := 10
	if err := zc.CreateRecord(ctx, provider.Record{
		Type:     "MX",
		Name:     "mail.example.co.uk",
		Content:  "relay.example.co.uk",
		TTL:      300,
		Priority: &p10,
	}); err != nil {
		t.Fatalf("CreateRecord MX failed: %v", err)
	}

	recs, err := zc.ListRecords(ctx, provider.RecordFilter{Type: "MX", Name: "mail.example.co.uk"})
	if err != nil {
		t.Fatalf("ListRecords MX failed: %v", err)
	}
	if len(recs) != 1 || recs[0].Priority == nil || *recs[0].Priority != 10 || recs[0].Content != "relay.example.co.uk" {
		t.Fatalf("unexpected MX record after create: %+v", recs)
	}

	p20 := 20
	if err := zc.UpdateRecord(ctx, recs[0].ID, provider.Record{
		Type:     "MX",
		Name:     "mail.example.co.uk",
		Content:  "relay.example.co.uk",
		TTL:      600,
		Priority: &p20,
	}); err != nil {
		t.Fatalf("UpdateRecord MX failed: %v", err)
	}

	recs, err = zc.ListRecords(ctx, provider.RecordFilter{Type: "MX", Name: "mail.example.co.uk"})
	if err != nil {
		t.Fatalf("ListRecords MX after update failed: %v", err)
	}
	if len(recs) != 1 || recs[0].Priority == nil || *recs[0].Priority != 20 || recs[0].TTL != 600 {
		t.Fatalf("unexpected MX record after update: %+v", recs)
	}
}
