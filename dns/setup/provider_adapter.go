// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package setup

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/darkpipe/darkpipe/dns/provider"
)

type ProviderContext struct {
	Domain string
	ZoneID string
}

type ErrUnsupportedRecordType struct{ RecordType string }

func (e ErrUnsupportedRecordType) Error() string {
	return fmt.Sprintf("unsupported record type: %s", e.RecordType)
}

type RecordApplyResult struct {
	RecordType string `json:"record_type"`
	Name       string `json:"name"`
	Action     string `json:"action"` // create|update|skip|fail
	ReasonCode string `json:"reason_code"`
	Reason     string `json:"reason"`
	Retryable  bool   `json:"retryable"`
}

type ProviderCapabilities = provider.Capabilities

type ProviderAdapter struct {
	inner provider.ZoneClient
	ctx   ProviderContext
	caps  ProviderCapabilities
}

// NewProviderAdapter wraps a zone-bound ZoneClient.
func NewProviderAdapter(client provider.ZoneClient) *ProviderAdapter {
	return &ProviderAdapter{
		inner: client,
		ctx: ProviderContext{
			Domain: client.Domain(),
			ZoneID: client.ZoneID(),
		},
		caps: client.Capabilities(),
	}
}

// NewProviderAdapterWithResolver resolves a domain to a ZoneClient via the provided Resolver.
func NewProviderAdapterWithResolver(ctx context.Context, resolver provider.Resolver, domain string) (*ProviderAdapter, error) {
	if resolver == nil {
		return nil, fmt.Errorf("DNS provider resolver is required for %s", domain)
	}
	client, err := resolver.Resolve(ctx, domain)
	if err != nil {
		var manualErr ErrManualGuideRequired
		if errors.As(err, &manualErr) {
			return nil, manualErr
		}
		return nil, fmt.Errorf("failed to initialize DNS provider for %s: %w", domain, err)
	}
	if client == nil {
		return nil, ErrManualGuideRequired{Provider: "unknown", Domain: domain}
	}
	return NewProviderAdapter(client), nil
}

func (a *ProviderAdapter) Context() ProviderContext { return a.ctx }

func (a *ProviderAdapter) Capabilities() ProviderCapabilities { return a.caps }

func (a *ProviderAdapter) ApplyRecord(ctx context.Context, rec provider.Record) RecordApplyResult {
	out := RecordApplyResult{RecordType: rec.Type, Name: rec.Name}
	if !a.caps.Types[rec.Type] {
		out.Action = "skip"
		out.ReasonCode = "unsupported_record_type"
		out.Reason = ErrUnsupportedRecordType{RecordType: rec.Type}.Error()
		out.Retryable = false
		return out
	}

	existing, err := a.inner.ListRecords(ctx, provider.RecordFilter{Type: rec.Type, Name: rec.Name})
	if err != nil {
		out.Action = "fail"
		out.ReasonCode = "list_failed"
		out.Reason = err.Error()
		out.Retryable = true
		return out
	}
	if len(existing) == 0 {
		return a.create(ctx, rec, out)
	}

	switch rec.Type {
	case "TXT":
		return a.applyTXT(ctx, rec, existing, out)
	case "MX":
		return a.applyMX(ctx, rec, existing, out)
	}

	if sameRecord(existing[0], rec) {
		return unchanged(out)
	}
	return a.update(ctx, existing[0].ID, rec, out)
}

// applyTXT changes only the TXT value that DarkPipe owns at this name (its SPF,
// DKIM or DMARC record) and leaves every other TXT value, such as a site
// verification record, as it is.
func (a *ProviderAdapter) applyTXT(ctx context.Context, rec provider.Record, existing []provider.Record, out RecordApplyResult) RecordApplyResult {
	kind := txtKind(rec.Content)
	var same, others []provider.Record
	for _, e := range existing {
		if sameRecord(e, rec) {
			return unchanged(out)
		}
		if kind != "" && txtKind(e.Content) == kind {
			same = append(same, e)
		} else {
			others = append(others, e)
		}
	}

	if len(same) > 1 {
		return conflict(out, fmt.Sprintf("%d %s records already exist at %s; keep one and add DarkPipe's value by hand", len(same), kindLabel(kind), rec.Name))
	}
	if a.caps.RecordSets && len(others) > 0 {
		// One record set holds every TXT value at this name, so writing ours
		// would replace the others.
		return conflict(out, fmt.Sprintf("%s already has %d other TXT value(s) in the same record set; add DarkPipe's value to that set by hand", rec.Name, len(others)))
	}
	if len(same) == 1 {
		return a.update(ctx, same[0].ID, rec, out)
	}
	return a.create(ctx, rec, out)
}

// applyMX never replaces or adds to MX records that point at another host,
// because either would send some or all of the domain's mail somewhere new.
func (a *ProviderAdapter) applyMX(ctx context.Context, rec provider.Record, existing []provider.Record, out RecordApplyResult) RecordApplyResult {
	var ours, others []provider.Record
	for _, e := range existing {
		if sameHost(e.Content, rec.Content) {
			ours = append(ours, e)
		} else {
			others = append(others, e)
		}
	}
	if len(others) > 0 {
		hosts := make([]string, 0, len(others))
		for _, e := range others {
			hosts = append(hosts, normalizeHost(e.Content))
		}
		return conflict(out, fmt.Sprintf("%s already has MX records for %s; remove them first if DarkPipe should receive this domain's mail", rec.Name, strings.Join(hosts, ", ")))
	}
	if len(ours) > 1 {
		return conflict(out, fmt.Sprintf("%s has %d MX records for %s; keep one", rec.Name, len(ours), normalizeHost(rec.Content)))
	}
	if sameRecord(ours[0], rec) {
		return unchanged(out)
	}
	return a.update(ctx, ours[0].ID, rec, out)
}

func (a *ProviderAdapter) create(ctx context.Context, rec provider.Record, out RecordApplyResult) RecordApplyResult {
	if err := a.inner.CreateRecord(ctx, rec); err != nil {
		out.Action = "fail"
		out.ReasonCode = "create_failed"
		out.Reason = err.Error()
		out.Retryable = true
		return out
	}
	out.Action = "create"
	out.ReasonCode = "created"
	return out
}

func (a *ProviderAdapter) update(ctx context.Context, id string, rec provider.Record, out RecordApplyResult) RecordApplyResult {
	if err := a.inner.UpdateRecord(ctx, id, rec); err != nil {
		out.Action = "fail"
		out.ReasonCode = "update_failed"
		out.Reason = err.Error()
		out.Retryable = true
		return out
	}
	out.Action = "update"
	out.ReasonCode = "updated"
	return out
}

func unchanged(out RecordApplyResult) RecordApplyResult {
	out.Action = "skip"
	out.ReasonCode = "unchanged"
	out.Reason = "record already has this value"
	return out
}

func conflict(out RecordApplyResult, reason string) RecordApplyResult {
	out.Action = "skip"
	out.ReasonCode = ReasonExistingRecordConflict
	out.Reason = reason
	out.Retryable = false
	return out
}

// ReasonExistingRecordConflict marks a record that was left for the user to
// add by hand because applying it would change records DarkPipe doesn't own.
const ReasonExistingRecordConflict = "existing_record_conflict"

// txtKind returns the version tag that identifies a DarkPipe-managed TXT
// value ("spf1", "dkim1" or "dmarc1"), or "" for any other TXT value.
func txtKind(content string) string {
	v := strings.ToLower(unquoteTXT(content))
	for _, k := range []string{"spf1", "dkim1", "dmarc1"} {
		if v == "v="+k || strings.HasPrefix(v, "v="+k+" ") || strings.HasPrefix(v, "v="+k+";") {
			return k
		}
	}
	return ""
}

func kindLabel(kind string) string {
	switch kind {
	case "spf1":
		return "SPF"
	case "dkim1":
		return "DKIM"
	case "dmarc1":
		return "DMARC"
	}
	return "TXT"
}

// unquoteTXT joins a TXT value that a provider returned as quoted strings
// ("part one" "part two") and trims surrounding space.
func unquoteTXT(content string) string {
	s := strings.TrimSpace(content)
	if !strings.HasPrefix(s, "\"") {
		return s
	}
	var b strings.Builder
	for _, part := range strings.Split(s, "\" \"") {
		b.WriteString(strings.Trim(part, "\""))
	}
	return b.String()
}

func normalizeHost(h string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
}

func sameHost(a, b string) bool { return normalizeHost(a) == normalizeHost(b) }

func sameRecord(e, rec provider.Record) bool {
	switch rec.Type {
	case "TXT":
		if unquoteTXT(e.Content) != unquoteTXT(rec.Content) {
			return false
		}
	case "MX", "CNAME":
		if !sameHost(e.Content, rec.Content) {
			return false
		}
	default:
		if strings.TrimSpace(e.Content) != strings.TrimSpace(rec.Content) {
			return false
		}
	}
	if rec.Type == "MX" && rec.Priority != nil {
		return e.Priority != nil && *e.Priority == *rec.Priority
	}
	return true
}
