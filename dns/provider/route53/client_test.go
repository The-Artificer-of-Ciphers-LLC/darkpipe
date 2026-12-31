// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package route53

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/route53"
	"github.com/darkpipe/darkpipe/dns/provider"
)

// Test compile-time interface compliance
func TestClient_ImplementsZoneClient(t *testing.T) {
	var _ provider.ZoneClient = (*Client)(nil)
}

func TestClient_Name(t *testing.T) {
	client := &Client{}
	if client.Name() != "route53" {
		t.Errorf("Expected name 'route53', got '%s'", client.Name())
	}
}

func TestUnboundClient_RequiresZone(t *testing.T) {
	c := &Client{}
	ctx := context.Background()
	if err := c.CreateRecord(ctx, provider.Record{Type: "TXT", Name: "example.com", Content: "v=spf1 -all", TTL: 300}); err == nil {
		t.Fatal("expected CreateRecord on unbound client to fail")
	}
	if err := c.UpdateRecord(ctx, "id", provider.Record{Type: "TXT", Name: "example.com", Content: "v=spf1 -all", TTL: 300}); err == nil {
		t.Fatal("expected UpdateRecord on unbound client to fail")
	}
	if _, err := c.ListRecords(ctx, provider.RecordFilter{Type: "TXT", Name: "example.com"}); err == nil {
		t.Fatal("expected ListRecords on unbound client to fail")
	}
}

func TestBuildResourceRecord_TXT(t *testing.T) {
	// Test TXT record quoting
	rec := provider.Record{
		Type:    "TXT",
		Content: "v=spf1 -all",
		TTL:     3600,
	}

	resourceRecords := buildResourceRecord(rec)
	if len(resourceRecords) != 1 {
		t.Errorf("Expected 1 resource record, got %d", len(resourceRecords))
	}

	expected := "\"v=spf1 -all\""
	if *resourceRecords[0].Value != expected {
		t.Errorf("Expected TXT value %q, got %q", expected, *resourceRecords[0].Value)
	}
}

func TestBuildResourceRecord_MX(t *testing.T) {
	// Test MX record with priority
	priority := 10
	rec := provider.Record{
		Type:     "MX",
		Content:  "mail.example.com",
		TTL:      3600,
		Priority: &priority,
	}

	resourceRecords := buildResourceRecord(rec)
	if len(resourceRecords) != 1 {
		t.Errorf("Expected 1 resource record, got %d", len(resourceRecords))
	}

	expected := "10 mail.example.com"
	if *resourceRecords[0].Value != expected {
		t.Errorf("Expected MX value %q, got %q", expected, *resourceRecords[0].Value)
	}
}

func TestExtractContent_TXT(t *testing.T) {
	// Test TXT record quote removal
	value := "\"v=spf1 -all\""
	result := extractContent(value, "TXT")
	expected := "v=spf1 -all"
	if result != expected {
		t.Errorf("Expected %q, got %q", expected, result)
	}
}

func TestExtractContent_MX(t *testing.T) {
	// Test MX record priority removal
	value := "10 mail.example.com"
	result := extractContent(value, "MX")
	expected := "mail.example.com"
	if result != expected {
		t.Errorf("Expected %q, got %q", expected, result)
	}
}

func TestExtractContent_A(t *testing.T) {
	// Test A record (no transformation)
	value := "192.0.2.1"
	result := extractContent(value, "A")
	if result != value {
		t.Errorf("Expected %q, got %q", value, result)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type xmlChangeRequest struct {
	ChangeBatch struct {
		Changes []struct {
			Action            string `xml:"Action"`
			ResourceRecordSet struct {
				Name            string `xml:"Name"`
				Type            string `xml:"Type"`
				TTL             int    `xml:"TTL"`
				ResourceRecords struct {
					ResourceRecord []struct {
						Value string `xml:"Value"`
					} `xml:"ResourceRecord"`
				} `xml:"ResourceRecords"`
			} `xml:"ResourceRecordSet"`
		} `xml:"Changes>Change"`
	} `xml:"ChangeBatch"`
}

func TestZoneClient_Contract(t *testing.T) {
	ctx := context.Background()
	type rrsetKey struct {
		name string
		typ  string
	}
	type storedRRSet struct {
		name   string
		typ    string
		ttl    int
		values []string
	}
	store := map[rrsetKey]storedRRSet{}

	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		xmlResp := func(status int, body string) (*http.Response, error) {
			return &http.Response{
				StatusCode: status,
				Header:     http.Header{"Content-Type": []string{"application/xml"}},
				Body:       io.NopCloser(bytes.NewBufferString(body)),
			}, nil
		}

		path := req.URL.Path
		switch {
		case req.Method == http.MethodGet && strings.HasSuffix(path, "/hostedzonesbyname"):
			if got := req.URL.Query().Get("dnsname"); got != "mail.example.co.uk." {
				t.Fatalf("expected dnsname=mail.example.co.uk., got %q", got)
			}
			return xmlResp(http.StatusOK, `<?xml version="1.0" encoding="UTF-8"?>
<ListHostedZonesByNameResponse xmlns="https://route53.amazonaws.com/doc/2013-04-01/">
  <HostedZones>
    <HostedZone>
      <Id>/hostedzone/Z999</Id>
      <Name>mail.example.co.uk.</Name>
      <CallerReference>ref-1</CallerReference>
    </HostedZone>
  </HostedZones>
  <IsTruncated>false</IsTruncated>
  <MaxItems>1</MaxItems>
</ListHostedZonesByNameResponse>`)

		case req.Method == http.MethodPost && strings.HasSuffix(path, "/hostedzone/Z999/rrset"):
			var parsed xmlChangeRequest
			if err := xml.NewDecoder(req.Body).Decode(&parsed); err != nil {
				t.Fatalf("decode ChangeResourceRecordSets XML: %v", err)
			}
			for _, ch := range parsed.ChangeBatch.Changes {
				var vals []string
				for _, rr := range ch.ResourceRecordSet.ResourceRecords.ResourceRecord {
					vals = append(vals, rr.Value)
				}
				k := rrsetKey{name: ch.ResourceRecordSet.Name, typ: ch.ResourceRecordSet.Type}
				store[k] = storedRRSet{
					name:   ch.ResourceRecordSet.Name,
					typ:    ch.ResourceRecordSet.Type,
					ttl:    ch.ResourceRecordSet.TTL,
					values: vals,
				}
			}
			return xmlResp(http.StatusOK, `<?xml version="1.0" encoding="UTF-8"?>
<ChangeResourceRecordSetsResponse xmlns="https://route53.amazonaws.com/doc/2013-04-01/">
  <ChangeInfo>
    <Id>/change/C123</Id>
    <Status>INSYNC</Status>
    <SubmittedAt>2026-01-01T00:00:00Z</SubmittedAt>
  </ChangeInfo>
</ChangeResourceRecordSetsResponse>`)

		case req.Method == http.MethodGet && strings.HasSuffix(path, "/hostedzone/Z999/rrset"):
			var b strings.Builder
			b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
			b.WriteString(`<ListResourceRecordSetsResponse xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><ResourceRecordSets>`)
			for _, s := range store {
				b.WriteString(`<ResourceRecordSet>`)
				b.WriteString(`<Name>` + s.name + `</Name>`)
				b.WriteString(`<Type>` + s.typ + `</Type>`)
				b.WriteString(`<TTL>` + strconv.Itoa(s.ttl) + `</TTL>`)
				b.WriteString(`<ResourceRecords>`)
				for _, v := range s.values {
					b.WriteString(`<ResourceRecord><Value>` + v + `</Value></ResourceRecord>`)
				}
				b.WriteString(`</ResourceRecords></ResourceRecordSet>`)
			}
			b.WriteString(`</ResourceRecordSets><IsTruncated>false</IsTruncated><MaxItems>100</MaxItems></ListResourceRecordSetsResponse>`)
			return xmlResp(http.StatusOK, b.String())

		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	r53Client := route53.New(route53.Options{
		Region:           "us-east-1",
		Credentials:      aws.AnonymousCredentials{},
		HTTPClient:       &http.Client{Transport: transport},
		RetryMaxAttempts: 1,
	})
	zc, err := newZoneClientWithClient(ctx, r53Client, "mail.example.co.uk")
	if err != nil {
		t.Fatalf("newZoneClientWithClient failed: %v", err)
	}
	if zc.Domain() != "mail.example.co.uk" || zc.ZoneID() != "Z999" {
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
		t.Fatalf("unexpected MX record after create (expected Priority=10): %+v", recs)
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
		t.Fatalf("unexpected MX record after update (expected Priority=20): %+v", recs)
	}
}

// Note: Full integration tests would require actual AWS credentials
// and a test hosted zone. These tests verify the structure and interface compliance.
// Real API testing should be done in a separate integration test suite.
