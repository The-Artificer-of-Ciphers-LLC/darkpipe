// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package health

import (
	"context"
	"fmt"
	"net"
	"os"
	"time"
)

// NewPostfixChecker returns a CheckFunc that checks SMTP connectivity on the given host (port 25).
// If host is empty, it falls back to MAIL_SERVER_HOST and then "localhost".
func NewPostfixChecker(host string) CheckFunc {
	return func(ctx context.Context) CheckResult {
		return CheckPostfixAddr(ctx, resolveMailAddr(host, "25"))
	}
}

// CheckPostfixAddr performs a TCP connection check to the specified SMTP address (host:port).
func CheckPostfixAddr(ctx context.Context, addr string) CheckResult {
	result := CheckResult{
		Name:   "postfix",
		Status: "ok",
	}

	// Create dialer with timeout
	var d net.Dialer
	d.Timeout = 2 * time.Second

	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		result.Status = "error"
		result.Message = fmt.Sprintf("failed to connect: %v", err)
		return result
	}
	defer conn.Close()

	result.Message = "SMTP port responsive"
	return result
}

// CheckPostfix performs a TCP connection check to the Postfix SMTP port.
// This validates that Postfix is listening and accepting connections.
// Uses MAIL_SERVER_HOST if set, otherwise localhost.
func CheckPostfix(ctx context.Context) CheckResult {
	return CheckPostfixAddr(ctx, resolveMailAddr("", "25"))
}

func resolveMailAddr(host, defaultPort string) string {
	if host == "" {
		host = os.Getenv("MAIL_SERVER_HOST")
	}
	if host == "" {
		host = "localhost"
	}
	if _, _, err := net.SplitHostPort(host); err == nil {
		return host
	}
	return net.JoinHostPort(host, defaultPort)
}
