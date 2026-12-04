// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package validate

import (
	"fmt"
	"net"
	"time"
)

// ValidatePort checks if a TCP port is accessible
func ValidatePort(hostname string, port int, timeout time.Duration) error {
	address := net.JoinHostPort(hostname, fmt.Sprintf("%d", port))
	conn, err := net.DialTimeout("tcp", address, timeout)
	if err != nil {
		return fmt.Errorf("port %d not accessible: %w", port, err)
	}
	defer conn.Close()

	return nil
}

// CheckLocalPorts checks which ports are already in use locally
func CheckLocalPorts(ports []int) ([]int, error) {
	inUse := []int{}

	for _, port := range ports {
		address := net.JoinHostPort("localhost", fmt.Sprintf("%d", port))
		conn, err := net.DialTimeout("tcp", address, 1*time.Second)
		if err == nil {
			// Port is in use
			conn.Close()
			inUse = append(inUse, port)
		}
	}

	return inUse, nil
}
