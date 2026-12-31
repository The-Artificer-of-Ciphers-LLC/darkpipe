// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package provisioning provides shared mail server endpoint defaults and URL
// normalization helpers used across autoconfig, autodiscover, mobileconfig,
// onboarding, and profileserver.
package provisioning

import (
	"net/url"
	"strings"
)

const (
	DefaultIMAPPort     = 993
	DefaultIMAPSecurity = "SSL"
	DefaultSMTPPort     = 587
	DefaultSMTPSecurity = "STARTTLS"
)

// MailEndpoint describes an incoming or outgoing mail server endpoint.
type MailEndpoint struct {
	Hostname string
	Port     int
	Security string
	UseSSL   bool
}

// MailSettings holds the canonical IMAP and SMTP settings for a mail host.
type MailSettings struct {
	IMAP MailEndpoint
	SMTP MailEndpoint
}

// DefaultMailSettings returns standard DarkPipe IMAP (993/SSL) and SMTP (587/STARTTLS) settings.
func DefaultMailSettings(hostname string) MailSettings {
	return MailSettings{
		IMAP: MailEndpoint{
			Hostname: hostname,
			Port:     DefaultIMAPPort,
			Security: DefaultIMAPSecurity,
			UseSSL:   true,
		},
		SMTP: MailEndpoint{
			Hostname: hostname,
			Port:     DefaultSMTPPort,
			Security: DefaultSMTPSecurity,
			UseSSL:   false,
		},
	}
}

// NormalizeBaseURL trims whitespace and trailing slashes, prepending https:// when no scheme is present.
func NormalizeBaseURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	trimmed = strings.TrimRight(trimmed, "/")
	if !strings.Contains(trimmed, "://") {
		return "https://" + trimmed
	}
	return trimmed
}

// ResolvePublicBaseURL selects publicBaseURL or falls back to webmailDomain, normalizing the result.
func ResolvePublicBaseURL(publicBaseURL, webmailDomain string) string {
	if normalized := NormalizeBaseURL(publicBaseURL); normalized != "" {
		return normalized
	}
	return NormalizeBaseURL(webmailDomain)
}

// ResolveBaseURL returns normalized publicBaseURL if non-empty, otherwise https://<hostname>.
func ResolveBaseURL(publicBaseURL, hostname string) string {
	if normalized := NormalizeBaseURL(publicBaseURL); normalized != "" {
		return normalized
	}
	return NormalizeBaseURL(hostname)
}

// ResolveDAVURLs derives default Stalwart CalDAV and CardDAV URLs when unset.
func ResolveDAVURLs(mailServerType, publicBaseURL, hostname, calDAVURL, cardDAVURL string) (string, string) {
	if mailServerType != "stalwart" {
		return calDAVURL, cardDAVURL
	}
	davBase := ResolveBaseURL(publicBaseURL, hostname)
	if davBase == "" {
		return calDAVURL, cardDAVURL
	}
	if calDAVURL == "" {
		calDAVURL = davBase + "/dav/cal"
	}
	if cardDAVURL == "" {
		cardDAVURL = davBase + "/dav/card"
	}
	return calDAVURL, cardDAVURL
}

// ResolveDAVTarget extracts the hostname and SSL flag from a DAV URL, falling back to fallbackHost.
func ResolveDAVTarget(rawURL, fallbackHost string, port int) (string, bool) {
	if u, err := url.Parse(rawURL); err == nil && u.Hostname() != "" {
		useSSL := port == 443 || strings.EqualFold(u.Scheme, "https")
		return u.Hostname(), useSSL
	}
	return fallbackHost, port == 443
}
