package migrationsource

import (
	"context"
	"testing"

	"github.com/darkpipe/darkpipe/deploy/setup/pkg/providers"
	"golang.org/x/oauth2"
)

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

func TestSetProviderFieldICloud(t *testing.T) {
	p := &providers.ICloudProvider{}
	if err := setProviderField(p, "email", "user@icloud.com"); err != nil {
		t.Fatalf("setProviderField(email) error: %v", err)
	}
	if err := setProviderField(p, "app_password", "abcd-efgh-ijkl-mnop"); err != nil {
		t.Fatalf("setProviderField(app_password) error: %v", err)
	}
	if p.Email != "user@icloud.com" {
		t.Fatalf("expected Email %q, got %q", "user@icloud.com", p.Email)
	}
	if p.AppPassword != "abcd-efgh-ijkl-mnop" {
		t.Fatalf("expected AppPassword %q, got %q", "abcd-efgh-ijkl-mnop", p.AppPassword)
	}
}

func TestSetProviderFieldICloudFromRegistry(t *testing.T) {
	p, err := providers.DefaultRegistry.Get("icloud")
	if err != nil {
		t.Fatalf("expected icloud provider in DefaultRegistry: %v", err)
	}
	if err := setProviderField(p, "email", "reg@icloud.com"); err != nil {
		t.Fatalf("setProviderField(email) error: %v", err)
	}
	if err := setProviderField(p, "app_password", "qwer-tyui-opas-dfgh"); err != nil {
		t.Fatalf("setProviderField(app_password) error: %v", err)
	}
	ic, ok := p.(*providers.ICloudProvider)
	if !ok {
		t.Fatalf("expected *providers.ICloudProvider, got %T", p)
	}
	if ic.Email != "reg@icloud.com" || ic.AppPassword != "qwer-tyui-opas-dfgh" {
		t.Fatalf("unexpected populated fields: Email=%q AppPassword=%q", ic.Email, ic.AppPassword)
	}
}

func TestClassifyError(t *testing.T) {
	err := classifyError(assertErr("login failed"))
	if _, ok := err.(ErrAuthFailed); !ok {
		t.Fatalf("expected ErrAuthFailed, got %T", err)
	}
}

func TestSetProviderToken_PropagatesGmailOAuthCreds(t *testing.T) {
	gp := &providers.GmailProvider{Email: "user@gmail.com"}
	tok := &oauth2.Token{AccessToken: "access-123", RefreshToken: "refresh-456"}
	cfg := &providers.OAuthConfig{
		ClientID:     "client-id-123",
		ClientSecret: "client-secret-456",
	}

	if err := setProviderToken(gp, tok, cfg); err != nil {
		t.Fatalf("setProviderToken error: %v", err)
	}
	if gp.Token != tok {
		t.Fatalf("expected Token to be set")
	}
	if gp.ClientID != "client-id-123" || gp.ClientSecret != "client-secret-456" {
		t.Fatalf("expected ClientID/ClientSecret propagated, got (%q, %q)", gp.ClientID, gp.ClientSecret)
	}
}

type assertErr string

func (e assertErr) Error() string { return string(e) }
