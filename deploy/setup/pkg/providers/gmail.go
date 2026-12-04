// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package providers

import (
	"context"
	"fmt"
	"os"

	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-webdav/caldav"
	"github.com/emersion/go-webdav/carddav"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// GmailProvider implements Provider for Gmail with OAuth2
type GmailProvider struct {
	Email        string
	Token        *oauth2.Token
	ClientID     string
	ClientSecret string
}

func init() {
	// Register Gmail provider in global registry
	DefaultRegistry.Register(&GmailProvider{})
}

func (p *GmailProvider) Name() string {
	return "Gmail"
}

func (p *GmailProvider) Slug() string {
	return "gmail"
}

func (p *GmailProvider) ConnectIMAP(ctx context.Context) (*imapclient.Client, error) {
	return connectIMAPXOAUTH2("imap.gmail.com", 993, p.Email, p.Token, "Gmail")
}

func (p *GmailProvider) oauthConfigWithFallback() *OAuthConfig {
	clientID, clientSecret := p.ClientID, p.ClientSecret
	if clientID == "" || clientSecret == "" {
		if cfg, err := GetGmailOAuthConfig(); err == nil {
			if clientID == "" {
				clientID = cfg.ClientID
			}
			if clientSecret == "" {
				clientSecret = cfg.ClientSecret
			}
		}
	}
	return &OAuthConfig{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Endpoint:     google.Endpoint,
	}
}

func (p *GmailProvider) ConnectCalDAV(ctx context.Context) (*caldav.Client, error) {
	// Create HTTP client with OAuth2 bearer auth
	tokenSource := TokenSourceFromToken(p.oauthConfigWithFallback(), p.Token)
	httpClient := oauth2.NewClient(ctx, tokenSource)

	// Create CalDAV client
	client, err := caldav.NewClient(httpClient, "https://www.googleapis.com/caldav/v2/")
	if err != nil {
		return nil, fmt.Errorf("failed to create CalDAV client: %w", err)
	}

	return client, nil
}

func (p *GmailProvider) ConnectCardDAV(ctx context.Context) (*carddav.Client, error) {
	// Create HTTP client with OAuth2 bearer auth
	tokenSource := TokenSourceFromToken(p.oauthConfigWithFallback(), p.Token)
	httpClient := oauth2.NewClient(ctx, tokenSource)

	// Create CardDAV client
	client, err := carddav.NewClient(httpClient, "https://www.googleapis.com/.well-known/carddav")
	if err != nil {
		return nil, fmt.Errorf("failed to create CardDAV client: %w", err)
	}

	return client, nil
}

func (p *GmailProvider) SupportsLabels() bool {
	return true
}

func (p *GmailProvider) SupportsAPI() bool {
	return false
}

func (p *GmailProvider) SupportsCalDAV() bool {
	return true
}

func (p *GmailProvider) SupportsCardDAV() bool {
	return true
}

func (p *GmailProvider) GetFolderMapping() map[string]string {
	// Gmail-specific folder mappings per locked decision
	return map[string]string{
		"[Gmail]/Sent Mail":     "Sent",
		"[Gmail]/Drafts":        "Drafts",
		"[Gmail]/Trash":         "Trash",
		"[Gmail]/Spam":          "Junk",
		"[Gmail]/All Mail":      "", // Skip
		"[Gmail]/Important":     "", // Skip
		"[Gmail]/Starred":       "", // Skip
	}
}

func (p *GmailProvider) GetSkipFolders() map[string]bool {
	return map[string]bool{
		"[Gmail]/All Mail":  true,
		"[Gmail]/Important": true,
		"[Gmail]/Starred":   true,
	}
}

func (p *GmailProvider) IMAPEndpoint() string {
	return "imap.gmail.com:993"
}

func (p *GmailProvider) CalDAVEndpoint() string {
	return "https://www.googleapis.com/caldav/v2/"
}

func (p *GmailProvider) CardDAVEndpoint() string {
	return "https://www.googleapis.com/.well-known/carddav"
}

func (p *GmailProvider) WizardPrompts() []WizardPrompt {
	return []WizardPrompt{
		{
			Type:     "oauth",
			Label:    "Gmail OAuth2 Authentication",
			Field:    "oauth",
			HelpText: "You will need to create OAuth2 credentials in Google Cloud Console. Set GMAIL_CLIENT_ID and GMAIL_CLIENT_SECRET environment variables.",
		},
		{
			Type:     "input",
			Label:    "Gmail Email Address",
			Field:    "email",
			HelpText: "Your full Gmail address (e.g., user@gmail.com)",
		},
	}
}

func (p *GmailProvider) SourceUser() string {
	return p.Email
}

func (p *GmailProvider) ApplyField(field, value string) error {
	switch field {
	case "email":
		p.Email = value
		return nil
	default:
		return fmt.Errorf("unknown field %q for provider %s", field, p.Slug())
	}
}

func (p *GmailProvider) OAuthConfig() (*OAuthConfig, error) {
	return GetGmailOAuthConfig()
}

func (p *GmailProvider) SetOAuthToken(token *oauth2.Token, cfg *OAuthConfig) {
	p.Token = token
	if cfg != nil {
		p.ClientID = cfg.ClientID
		p.ClientSecret = cfg.ClientSecret
	}
}

// GetGmailOAuthConfig returns OAuth2 config for Gmail
// Requires GMAIL_CLIENT_ID and GMAIL_CLIENT_SECRET environment variables
func GetGmailOAuthConfig() (*OAuthConfig, error) {
	clientID := os.Getenv("GMAIL_CLIENT_ID")
	clientSecret := os.Getenv("GMAIL_CLIENT_SECRET")

	if clientID == "" || clientSecret == "" {
		return nil, fmt.Errorf("GMAIL_CLIENT_ID and GMAIL_CLIENT_SECRET environment variables required")
	}

	return &OAuthConfig{
		ProviderName: "Gmail",
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Scopes: []string{
			"https://mail.google.com/",                    // Full IMAP access
			"https://www.googleapis.com/auth/calendar",    // CalDAV
			"https://www.googleapis.com/auth/contacts",    // CardDAV
		},
		Endpoint: google.Endpoint,
	}, nil
}
