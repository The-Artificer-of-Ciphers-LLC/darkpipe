// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package migrationsource

import (
	"context"
	"fmt"
	"strings"

	"github.com/AlecAivazis/survey/v2"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/oauthflow"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/providers"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-webdav/caldav"
	"github.com/emersion/go-webdav/carddav"
	"github.com/pterm/pterm"
)

type Capability string

const (
	CapabilityLabels  Capability = "labels"
	CapabilityCalDAV  Capability = "caldav"
	CapabilityCardDAV Capability = "carddav"
	CapabilityAPI     Capability = "api"
)

type SourceAdapters struct {
	IMAP    *imapclient.Client
	CalDAV  *caldav.Client
	CardDAV *carddav.Client
}

type SourceMetadata struct {
	ProviderSlug string
	ProviderName string
	Capabilities map[Capability]bool
	Endpoints    map[string]string
	Counts       map[string]int
}

type Module interface {
	Authenticate(ctx context.Context, provider providers.Provider) error
	OpenAdapters(ctx context.Context, provider providers.Provider) (*SourceAdapters, error)
	Capabilities(provider providers.Provider) map[Capability]bool
	DiscoverMetadata(ctx context.Context, provider providers.Provider) (*SourceMetadata, error)
}

// Typed interface errors.
type ErrAuthFailed struct{ Cause error }

func (e ErrAuthFailed) Error() string { return fmt.Sprintf("authentication failed: %v", e.Cause) }

type ErrMissingScope struct{ Scope string }

func (e ErrMissingScope) Error() string { return fmt.Sprintf("missing required scope: %s", e.Scope) }

type ErrRateLimited struct{ RetryAfterSeconds int }

func (e ErrRateLimited) Error() string {
	return fmt.Sprintf("rate limited; retry after %d seconds", e.RetryAfterSeconds)
}

type ErrUnsupportedCapability struct{ Capability Capability }

func (e ErrUnsupportedCapability) Error() string {
	return fmt.Sprintf("unsupported capability: %s", e.Capability)
}

type ErrTemporaryNetwork struct{ Cause error }

func (e ErrTemporaryNetwork) Error() string {
	return fmt.Sprintf("temporary network error: %v", e.Cause)
}

// PromptUI abstracts user prompts and informational output for source authentication.
type PromptUI interface {
	AskInput(label, help string, secret bool) (string, error)
	ShowInfo(label, help string)
}

type surveyPromptUI struct{}

func (surveyPromptUI) AskInput(label, help string, secret bool) (string, error) {
	var value string
	if secret {
		if err := survey.AskOne(&survey.Password{Message: label, Help: help}, &value); err != nil {
			return "", err
		}
		return value, nil
	}
	if err := survey.AskOne(&survey.Input{Message: label, Help: help}, &value); err != nil {
		return "", err
	}
	return value, nil
}

func (surveyPromptUI) ShowInfo(label, help string) {
	pterm.Info.Println(label)
	if help != "" {
		fmt.Println(help)
		fmt.Println()
	}
}

type DefaultModule struct {
	ui      PromptUI
	oauth   oauthflow.Module
	oauthUI oauthflow.UINotifier
}

func New() Module {
	return NewWithDeps(surveyPromptUI{}, oauthflow.New(), oauthflow.NewPTermUI())
}

func NewWithDeps(ui PromptUI, oauth oauthflow.Module, oauthUI oauthflow.UINotifier) Module {
	if ui == nil {
		ui = surveyPromptUI{}
	}
	if oauth == nil {
		oauth = oauthflow.New()
	}
	if oauthUI == nil {
		oauthUI = oauthflow.NewPTermUI()
	}
	return &DefaultModule{
		ui:      ui,
		oauth:   oauth,
		oauthUI: oauthUI,
	}
}

func (m *DefaultModule) Authenticate(ctx context.Context, provider providers.Provider) error {
	prompts := provider.WizardPrompts()
	for _, prompt := range prompts {
		switch prompt.Type {
		case "oauth":
			op, ok := provider.(providers.OAuthProvider)
			if !ok {
				return classifyError(ErrUnsupportedCapability{Capability: CapabilityAPI})
			}
			oauthCfg, err := op.OAuthConfig()
			if err != nil {
				return classifyError(err)
			}
			token, err := m.oauth.RunDeviceFlow(ctx, *oauthCfg, m.oauthUI, oauthflow.Config{})
			if err != nil {
				return classifyError(err)
			}
			op.SetOAuthToken(token, oauthCfg)
		case "input":
			secret := strings.Contains(strings.ToLower(prompt.Field), "password")
			value, err := m.ui.AskInput(prompt.Label, prompt.HelpText, secret)
			if err != nil {
				return classifyError(err)
			}
			if err := provider.ApplyField(prompt.Field, value); err != nil {
				return classifyError(err)
			}
		case "info":
			m.ui.ShowInfo(prompt.Label, prompt.HelpText)
		}
	}
	return nil
}

func (m *DefaultModule) OpenAdapters(ctx context.Context, provider providers.Provider) (*SourceAdapters, error) {
	imapClient, err := provider.ConnectIMAP(ctx)
	if err != nil {
		return nil, classifyError(fmt.Errorf("IMAP connection failed: %w", err))
	}

	adapters := &SourceAdapters{IMAP: imapClient}
	if provider.SupportsCalDAV() {
		if c, err := provider.ConnectCalDAV(ctx); err == nil {
			adapters.CalDAV = c
		} else {
			pterm.Warning.Printf("CalDAV connection failed (skipping calendars): %v\n", err)
		}
	}
	if provider.SupportsCardDAV() {
		if c, err := provider.ConnectCardDAV(ctx); err == nil {
			adapters.CardDAV = c
		} else {
			pterm.Warning.Printf("CardDAV connection failed (skipping contacts): %v\n", err)
		}
	}

	return adapters, nil
}

func (m *DefaultModule) Capabilities(provider providers.Provider) map[Capability]bool {
	return map[Capability]bool{
		CapabilityLabels:  provider.SupportsLabels(),
		CapabilityCalDAV:  provider.SupportsCalDAV(),
		CapabilityCardDAV: provider.SupportsCardDAV(),
		CapabilityAPI:     provider.SupportsAPI(),
	}
}

func (m *DefaultModule) DiscoverMetadata(ctx context.Context, provider providers.Provider) (*SourceMetadata, error) {
	meta := &SourceMetadata{
		ProviderSlug: provider.Slug(),
		ProviderName: provider.Name(),
		Capabilities: m.Capabilities(provider),
		Endpoints: map[string]string{
			"imap":    provider.IMAPEndpoint(),
			"caldav":  provider.CalDAVEndpoint(),
			"carddav": provider.CardDAVEndpoint(),
		},
		Counts: map[string]int{},
	}

	if mp, ok := provider.(providers.MetadataProvider); ok {
		if counts, err := mp.DiscoverCounts(ctx); err == nil {
			for k, v := range counts {
				meta.Counts[k] = v
			}
		}
	}

	return meta, nil
}

func classifyError(err error) error {
	if err == nil {
		return nil
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "scope") {
		return ErrMissingScope{Scope: "unknown"}
	}
	if strings.Contains(msg, "rate") || strings.Contains(msg, "too many") {
		return ErrRateLimited{RetryAfterSeconds: 60}
	}
	if strings.Contains(msg, "timeout") || strings.Contains(msg, "temporary") || strings.Contains(msg, "connection") || strings.Contains(msg, "dial") {
		return ErrTemporaryNetwork{Cause: err}
	}
	if strings.Contains(msg, "oauth") || strings.Contains(msg, "auth") || strings.Contains(msg, "login failed") {
		return ErrAuthFailed{Cause: err}
	}
	return err
}
