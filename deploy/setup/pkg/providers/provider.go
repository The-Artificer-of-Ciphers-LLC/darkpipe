// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package providers

import (
	"context"
	"crypto/tls"
	"fmt"
	"reflect"

	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-webdav/caldav"
	"github.com/emersion/go-webdav/carddav"
	"golang.org/x/oauth2"
)

// Provider abstracts authentication and capabilities for email/calendar/contact providers
type Provider interface {
	// Name returns display name ("Gmail", "Outlook", etc.)
	Name() string

	// Slug returns CLI identifier ("gmail", "outlook", etc.)
	Slug() string

	// ConnectIMAP authenticates and returns IMAP client
	ConnectIMAP(ctx context.Context) (*imapclient.Client, error)

	// ConnectCalDAV returns CalDAV client or nil if unsupported
	ConnectCalDAV(ctx context.Context) (*caldav.Client, error)

	// ConnectCardDAV returns CardDAV client or nil if unsupported
	ConnectCardDAV(ctx context.Context) (*carddav.Client, error)

	// SupportsLabels returns true for Gmail-style labels vs folders
	SupportsLabels() bool

	// SupportsAPI returns true if provider has API (MailCow/Mailu)
	SupportsAPI() bool

	// SupportsCalDAV returns true if CalDAV is available
	SupportsCalDAV() bool

	// SupportsCardDAV returns true if CardDAV is available
	SupportsCardDAV() bool

	// GetFolderMapping returns provider-specific folder mappings
	GetFolderMapping() map[string]string

	// GetSkipFolders returns folders to skip
	GetSkipFolders() map[string]bool

	// IMAPEndpoint returns IMAP server:port
	IMAPEndpoint() string

	// CalDAVEndpoint returns CalDAV base URL
	CalDAVEndpoint() string

	// CardDAVEndpoint returns CardDAV base URL
	CardDAVEndpoint() string

	// WizardPrompts returns provider-specific prompts for wizard
	WizardPrompts() []WizardPrompt

	// SourceUser returns the configured source principal/email for the provider
	SourceUser() string

	// ApplyField applies a wizard prompt field value to the provider configuration
	ApplyField(field, value string) error
}

// OAuthProvider is an optional interface for providers that authenticate via OAuth2.
type OAuthProvider interface {
	OAuthConfig() (*OAuthConfig, error)
	SetOAuthToken(token *oauth2.Token, cfg *OAuthConfig)
}

// MetadataProvider is an optional interface for providers that expose API-backed count metadata.
type MetadataProvider interface {
	DiscoverCounts(ctx context.Context) (map[string]int, error)
}

// WizardPrompt represents a wizard prompt for provider configuration
type WizardPrompt struct {
	Type     string // "oauth", "input", "info"
	Label    string
	Field    string
	HelpText string
}

// Registry manages provider factories and creates fresh provider instances.
type Registry struct {
	factories map[string]func() Provider
}

// NewRegistry creates a new provider registry
func NewRegistry() *Registry {
	return &Registry{
		factories: make(map[string]func() Provider),
	}
}

// Register adds a provider to the registry
func (r *Registry) Register(p Provider) {
	t := reflect.TypeOf(p)
	if t != nil && t.Kind() == reflect.Ptr && t.Elem().Kind() == reflect.Struct {
		elemType := t.Elem()
		r.factories[p.Slug()] = func() Provider {
			return reflect.New(elemType).Interface().(Provider)
		}
		return
	}
	r.factories[p.Slug()] = func() Provider {
		return p
	}
}

// Get retrieves a fresh provider instance by slug
func (r *Registry) Get(slug string) (Provider, error) {
	factory, ok := r.factories[slug]
	if !ok {
		return nil, fmt.Errorf("provider %q not found", slug)
	}
	return factory(), nil
}

// List returns all registered provider slugs
func (r *Registry) List() []string {
	slugs := make([]string, 0, len(r.factories))
	for slug := range r.factories {
		slugs = append(slugs, slug)
	}
	return slugs
}

// DefaultRegistry is the global provider registry
var DefaultRegistry = NewRegistry()

func dialIMAPTLS(host string, port int, label string) (*imapclient.Client, error) {
	endpoint := fmt.Sprintf("%s:%d", host, port)
	conn, err := tls.Dial("tcp", endpoint, &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to dial %s IMAP: %w", label, err)
	}
	return imapclient.New(conn, nil), nil
}

func connectIMAPPassword(host string, port int, username, password, label string) (*imapclient.Client, error) {
	client, err := dialIMAPTLS(host, port, label)
	if err != nil {
		return nil, err
	}
	if err := client.Login(username, password).Wait(); err != nil {
		client.Close()
		return nil, fmt.Errorf("login failed: %w", err)
	}
	return client, nil
}

func connectIMAPXOAUTH2(host string, port int, email string, token *oauth2.Token, label string) (*imapclient.Client, error) {
	if token == nil {
		return nil, fmt.Errorf("%s OAuth2 token not set", label)
	}
	client, err := dialIMAPTLS(host, port, label)
	if err != nil {
		return nil, err
	}
	saslClient := NewXOAUTH2Client(email, token.AccessToken)
	if err := client.Authenticate(saslClient); err != nil {
		client.Close()
		return nil, fmt.Errorf("XOAUTH2 authentication failed: %w", err)
	}
	return client, nil
}
