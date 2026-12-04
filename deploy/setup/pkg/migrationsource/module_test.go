// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package migrationsource

import (
	"context"
	"errors"
	"testing"

	"github.com/darkpipe/darkpipe/deploy/setup/pkg/oauthflow"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/providers"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-webdav/caldav"
	"github.com/emersion/go-webdav/carddav"
	"golang.org/x/oauth2"
)

type stubPromptUI struct {
	answers map[string]string
	secrets []bool
	infos   []string
}

func (s *stubPromptUI) AskInput(label, _ string, secret bool) (string, error) {
	s.secrets = append(s.secrets, secret)
	if v, ok := s.answers[label]; ok {
		return v, nil
	}
	return "", errors.New("missing stub answer for " + label)
}

func (s *stubPromptUI) ShowInfo(label, _ string) {
	s.infos = append(s.infos, label)
}

type stubOAuthModule struct {
	token  *oauth2.Token
	err    error
	called bool
}

func (s *stubOAuthModule) RunDeviceFlow(_ context.Context, _ providers.OAuthConfig, _ oauthflow.UINotifier, _ oauthflow.Config) (*oauth2.Token, error) {
	s.called = true
	return s.token, s.err
}

type stubMetadataProvider struct {
	providers.GenericProvider
	counts map[string]int
	imapErr error
}

func (s *stubMetadataProvider) DiscoverCounts(_ context.Context) (map[string]int, error) {
	return s.counts, nil
}

func (s *stubMetadataProvider) ConnectIMAP(_ context.Context) (*imapclient.Client, error) {
	if s.imapErr != nil {
		return nil, s.imapErr
	}
	return nil, errors.New("not implemented")
}

func (s *stubMetadataProvider) ConnectCalDAV(_ context.Context) (*caldav.Client, error) {
	return nil, nil
}

func (s *stubMetadataProvider) ConnectCardDAV(_ context.Context) (*carddav.Client, error) {
	return nil, nil
}

func TestCapabilities(t *testing.T) {
	m := New()
	p := &providers.GenericProvider{CalDAVURL: "https://cal.example.com", CardDAVURL: "https://card.example.com"}
	caps := m.Capabilities(p)
	if !caps[CapabilityCalDAV] || !caps[CapabilityCardDAV] {
		t.Fatalf("expected caldav/carddav capabilities true, got %#v", caps)
	}
}

func TestDiscoverMetadata(t *testing.T) {
	m := New()
	p := &providers.GenericProvider{IMAPHost: "imap.example.com", IMAPPort: 993, UseTLS: true}
	meta, err := m.DiscoverMetadata(context.Background(), p)
	if err != nil {
		t.Fatalf("DiscoverMetadata error: %v", err)
	}
	if meta.ProviderSlug != "generic" {
		t.Fatalf("expected generic slug, got %s", meta.ProviderSlug)
	}
	if meta.Endpoints["imap"] == "" {
		t.Fatalf("expected imap endpoint")
	}
}

func TestDiscoverMetadata_MetadataProvider(t *testing.T) {
	m := New()
	p := &stubMetadataProvider{
		GenericProvider: providers.GenericProvider{IMAPHost: "imap.example.com", IMAPPort: 993, UseTLS: true},
		counts:          map[string]int{"mailboxes": 4, "domains": 2},
	}
	meta, err := m.DiscoverMetadata(context.Background(), p)
	if err != nil {
		t.Fatalf("DiscoverMetadata error: %v", err)
	}
	if meta.Counts["mailboxes"] != 4 || meta.Counts["domains"] != 2 {
		t.Fatalf("expected metadata counts from MetadataProvider, got %#v", meta.Counts)
	}
}

func TestAuthenticate_InputAndInfoPrompts(t *testing.T) {
	p, err := providers.DefaultRegistry.Get("icloud")
	if err != nil {
		t.Fatalf("expected icloud provider in DefaultRegistry: %v", err)
	}
	ui := &stubPromptUI{
		answers: map[string]string{
			"iCloud Email Address":  "reg@icloud.com",
			"App-Specific Password": "qwer-tyui-opas-dfgh",
		},
	}
	m := NewWithDeps(ui, nil, nil)
	if err := m.Authenticate(context.Background(), p); err != nil {
		t.Fatalf("Authenticate error: %v", err)
	}
	if p.SourceUser() != "reg@icloud.com" {
		t.Fatalf("expected SourceUser %q, got %q", "reg@icloud.com", p.SourceUser())
	}
	if len(ui.infos) != 1 || len(ui.secrets) != 2 || ui.secrets[0] || !ui.secrets[1] {
		t.Fatalf("unexpected prompt interactions: infos=%v secrets=%v", ui.infos, ui.secrets)
	}
}

func TestAuthenticate_OAuthProvider(t *testing.T) {
	t.Setenv("GMAIL_CLIENT_ID", "client-id-123")
	t.Setenv("GMAIL_CLIENT_SECRET", "client-secret-456")

	gp := &providers.GmailProvider{}
	tok := &oauth2.Token{AccessToken: "access-123", RefreshToken: "refresh-456"}
	oauthStub := &stubOAuthModule{token: tok}
	ui := &stubPromptUI{
		answers: map[string]string{
			"Gmail Email Address": "user@gmail.com",
		},
	}

	m := NewWithDeps(ui, oauthStub, nil)
	if err := m.Authenticate(context.Background(), gp); err != nil {
		t.Fatalf("Authenticate error: %v", err)
	}
	if !oauthStub.called {
		t.Fatalf("expected OAuth device flow to be invoked")
	}
	if gp.Token != tok || gp.ClientID != "client-id-123" || gp.ClientSecret != "client-secret-456" {
		t.Fatalf("expected OAuth credentials propagated, got token=%v id=%q secret=%q", gp.Token, gp.ClientID, gp.ClientSecret)
	}
	if gp.SourceUser() != "user@gmail.com" {
		t.Fatalf("expected SourceUser %q, got %q", "user@gmail.com", gp.SourceUser())
	}
}

func TestOpenAdapters_ClassifiesIMAPErrors(t *testing.T) {
	m := New()
	p := &stubMetadataProvider{imapErr: errors.New("dial timeout")}
	_, err := m.OpenAdapters(context.Background(), p)
	if _, ok := err.(ErrTemporaryNetwork); !ok {
		t.Fatalf("expected ErrTemporaryNetwork, got %T (%v)", err, err)
	}
}

func TestClassifyError(t *testing.T) {
	err := classifyError(errors.New("login failed"))
	if _, ok := err.(ErrAuthFailed); !ok {
		t.Fatalf("expected ErrAuthFailed, got %T", err)
	}
}
