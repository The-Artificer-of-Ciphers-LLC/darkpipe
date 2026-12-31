// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package health

import "context"

// NewPostfixChecker returns a CheckFunc that checks SMTP connectivity on the given host (port 25).
// If host is empty, it falls back to MAIL_SERVER_HOST and then "localhost".
func NewPostfixChecker(host string) CheckFunc {
	return NewTCPChecker("postfix", host, "25", "SMTP port responsive")
}

// CheckPostfixAddr performs a TCP connection check to the specified SMTP address (host:port).
func CheckPostfixAddr(ctx context.Context, addr string) CheckResult {
	return CheckTCPAddr(ctx, "postfix", addr, "SMTP port responsive")
}

// CheckPostfix performs a TCP connection check to the Postfix SMTP port.
// This validates that Postfix is listening and accepting connections.
// Uses MAIL_SERVER_HOST if set, otherwise localhost.
func CheckPostfix(ctx context.Context) CheckResult {
	return CheckPostfixAddr(ctx, resolveMailAddr("", "25"))
}
