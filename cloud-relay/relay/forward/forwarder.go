// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


// Package forward provides transport abstraction and delivery pipeline for
// forwarding mail from the cloud relay to the home device.
package forward

import "context"

// Message represents an email envelope and raw message payload.
type Message struct {
	From string
	To   []string
	Body []byte
}

// Forwarder defines the interface for forwarding mail to the home device.
type Forwarder interface {
	// Forward delivers msg to the home device or queues it for retry when configured.
	Forward(ctx context.Context, msg Message) error

	// Close stops background workers and releases any resources held by the forwarder.
	Close() error
}
