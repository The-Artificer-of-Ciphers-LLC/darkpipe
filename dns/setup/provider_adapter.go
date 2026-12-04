// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package setup

import (
	"context"
	"errors"
	"fmt"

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

	if err := a.inner.UpdateRecord(ctx, existing[0].ID, rec); err != nil {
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
