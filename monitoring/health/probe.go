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

// NewTCPChecker returns a CheckFunc that probes a TCP port on host (falling back to
// MAIL_SERVER_HOST and then "localhost" when host is empty).
func NewTCPChecker(name, host, defaultPort, successMessage string) CheckFunc {
	return func(ctx context.Context) CheckResult {
		return CheckTCPAddr(ctx, name, resolveMailAddr(host, defaultPort), successMessage)
	}
}

// CheckTCPAddr performs a TCP connection check to the specified address (host:port).
func CheckTCPAddr(ctx context.Context, name, addr, successMessage string) CheckResult {
	result := CheckResult{
		Name:   name,
		Status: "ok",
	}

	var d net.Dialer
	d.Timeout = 2 * time.Second

	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		result.Status = "error"
		result.Message = fmt.Sprintf("failed to connect: %v", err)
		return result
	}
	defer conn.Close()

	result.Message = successMessage
	return result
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
