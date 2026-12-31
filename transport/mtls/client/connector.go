// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


// Package client provides an mTLS client for the home-device side of
// DarkPipe's alternative transport, using the shared ADR-0007 TLS 1.3
// post-quantum policy.
package client

import (
	"context"
	"crypto/tls"
	"fmt"

	"github.com/darkpipe/darkpipe/transport/mtls"
)

// Client is an mTLS client that dials a cloud relay server using strict
// TLS 1.3 post-quantum mutual TLS.
type Client struct {
	serverAddr string
	tlsConfig  *tls.Config
}

// NewClient creates a new mTLS client. It loads the CA certificate used to
// verify the server and the client's own certificate/key pair.
//
// serverAddr:     host:port of the mTLS server
// caCertPath:     PEM file containing the CA certificate (used to verify server cert)
// clientCertPath: PEM file containing the client's certificate
// clientKeyPath:  PEM file containing the client's private key
func NewClient(serverAddr, caCertPath, clientCertPath, clientKeyPath string) (*Client, error) {
	tlsConfig, err := mtls.NewClientTLSConfig(caCertPath, clientCertPath, clientKeyPath)
	if err != nil {
		return nil, err
	}

	return &Client{
		serverAddr: serverAddr,
		tlsConfig:  tlsConfig,
	}, nil
}

// Connect performs a single TLS dial to the server.
// The caller is responsible for closing the returned connection.
func (c *Client) Connect(ctx context.Context) (*tls.Conn, error) {
	dialer := &tls.Dialer{Config: c.tlsConfig}
	conn, err := dialer.DialContext(ctx, "tcp", c.serverAddr)
	if err != nil {
		return nil, fmt.Errorf("tls dial %s: %w", c.serverAddr, err)
	}

	tlsConn, ok := conn.(*tls.Conn)
	if !ok {
		conn.Close()
		return nil, fmt.Errorf("unexpected connection type from tls.Dialer")
	}

	return tlsConn, nil
}
