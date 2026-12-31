// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package provisioning

import "testing"

func TestDefaultMailSettings(t *testing.T) {
	t.Parallel()

	s := DefaultMailSettings("mail.example.com")
	if s.IMAP.Hostname != "mail.example.com" || s.IMAP.Port != 993 || s.IMAP.Security != "SSL" || !s.IMAP.UseSSL {
		t.Fatalf("unexpected IMAP settings: %+v", s.IMAP)
	}
	if s.SMTP.Hostname != "mail.example.com" || s.SMTP.Port != 587 || s.SMTP.Security != "STARTTLS" || s.SMTP.UseSSL {
		t.Fatalf("unexpected SMTP settings: %+v", s.SMTP)
	}
}

func TestNormalizeAndResolveURLs(t *testing.T) {
	t.Parallel()

	if got := ResolvePublicBaseURL(" portal.example.com/ ", "ignored.example.com"); got != "https://portal.example.com" {
		t.Fatalf("ResolvePublicBaseURL = %q, want https://portal.example.com", got)
	}
	if got := ResolvePublicBaseURL("", "http://webmail.example.com/"); got != "http://webmail.example.com" {
		t.Fatalf("ResolvePublicBaseURL fallback = %q, want http://webmail.example.com", got)
	}
	if got := ResolveBaseURL("", "mail.example.com"); got != "https://mail.example.com" {
		t.Fatalf("ResolveBaseURL = %q, want https://mail.example.com", got)
	}

	cal, card := ResolveDAVURLs("stalwart", "https://portal.example.com/", "mail.example.com", "", "")
	if cal != "https://portal.example.com/dav/cal" || card != "https://portal.example.com/dav/card" {
		t.Fatalf("ResolveDAVURLs = (%q, %q)", cal, card)
	}

	host, ssl := ResolveDAVTarget("https://dav.example.com:8443/dav/cal", "mail.example.com", 8443)
	if host != "dav.example.com" || !ssl {
		t.Fatalf("ResolveDAVTarget = (%q, %v), want (dav.example.com, true)", host, ssl)
	}
}
