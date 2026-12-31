// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package health

import "context"

// NewIMAPChecker returns a CheckFunc that checks IMAP SSL connectivity on the given host (port 993).
// If host is empty, it falls back to MAIL_SERVER_HOST and then "localhost".
func NewIMAPChecker(host string) CheckFunc {
	return NewTCPChecker("imap", host, "993", "IMAP port responsive")
}

// CheckIMAPAddr performs a TCP connection check to the specified IMAP address (host:port).
func CheckIMAPAddr(ctx context.Context, addr string) CheckResult {
	return CheckTCPAddr(ctx, "imap", addr, "IMAP port responsive")
}

// CheckIMAP performs a TCP connection check to the IMAP SSL port.
// This validates that the IMAP server is listening and accepting connections.
// Uses MAIL_SERVER_HOST if set, otherwise localhost.
func CheckIMAP(ctx context.Context) CheckResult {
	return CheckIMAPAddr(ctx, resolveMailAddr("", "993"))
}
