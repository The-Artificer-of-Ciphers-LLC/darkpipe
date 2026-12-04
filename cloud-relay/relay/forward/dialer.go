// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 The Artificer of Ciphers, LLC

package forward

import (
	"context"
	"fmt"
	"net"

	"github.com/darkpipe/darkpipe/transport/mtls/client"
)

// Dialer establishes a single-attempt connection to the home device's SMTP server.
type Dialer interface {
	DialContext(ctx context.Context) (net.Conn, error)
}

// WireGuardDialer dials the home device's SMTP server over a WireGuard tunnel.
type WireGuardDialer struct {
	homeAddr string
	dialer   *net.Dialer
}

// NewWireGuardDialer creates a Dialer for WireGuard transport.
func NewWireGuardDialer(homeAddr string) *WireGuardDialer {
	return &WireGuardDialer{
		homeAddr: homeAddr,
		dialer:   &net.Dialer{},
	}
}

// DialContext opens a TCP connection to the home device through the WireGuard tunnel.
func (d *WireGuardDialer) DialContext(ctx context.Context) (net.Conn, error) {
	conn, err := d.dialer.DialContext(ctx, "tcp", d.homeAddr)
	if err != nil {
		return nil, fmt.Errorf("dial via WireGuard: %w", err)
	}
	return conn, nil
}

// MTLSDialer dials the home device's SMTP server using a single-attempt mTLS connection.
type MTLSDialer struct {
	mtlsClient *client.Client
}

// NewMTLSDialer creates a Dialer for mTLS transport.
func NewMTLSDialer(caCert, clientCert, clientKey, homeAddr string) (*MTLSDialer, error) {
	mtlsClient, err := client.NewClient(homeAddr, caCert, clientCert, clientKey)
	if err != nil {
		return nil, fmt.Errorf("create mTLS client: %w", err)
	}
	return &MTLSDialer{mtlsClient: mtlsClient}, nil
}

// DialContext performs a single mTLS dial to the home device.
func (d *MTLSDialer) DialContext(ctx context.Context) (net.Conn, error) {
	conn, err := d.mtlsClient.Connect(ctx)
	if err != nil {
		return nil, fmt.Errorf("mTLS connect: %w", err)
	}
	return conn, nil
}
