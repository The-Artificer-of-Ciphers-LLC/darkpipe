// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


// Package monitor provides WireGuard tunnel health monitoring via handshake
// timestamp inspection. It uses wgctrl to read the kernel (or userspace)
// WireGuard device state and alerts when the latest handshake exceeds a
// configurable age threshold.
//
// With PersistentKeepalive=25, a healthy tunnel refreshes handshakes roughly
// every two minutes. The default alert threshold is five minutes -- long enough
// to avoid false positives, short enough to catch real outages quickly.
package monitor

import (
	"errors"
	"fmt"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// DefaultMaxHandshakeAge is the default threshold for stale handshakes.
// With PersistentKeepalive=25s, handshakes refresh every ~2 minutes.
// Five minutes gives comfortable margin before alerting.
const DefaultMaxHandshakeAge = 5 * time.Minute

// PeerHealth holds the health state of a single WireGuard peer.
type PeerHealth struct {
	PublicKey    string
	HandshakeAge time.Duration
	Healthy      bool
}

// TunnelHealth holds the aggregated health state of a WireGuard device.
type TunnelHealth struct {
	DeviceName string
	Peers      []PeerHealth
	Healthy    bool
	Error      string
}

// wgClient abstracts wgctrl.Client for testing. In production this is a
// real wgctrl.Client; in tests it can be replaced with a mock.
type wgClient interface {
	Device(name string) (*wgtypes.Device, error)
	Close() error
}

// newClient is the default factory function. Tests override this via
// checkTunnelHealthWithClient.
var newClient = func() (wgClient, error) {
	return wgctrl.New()
}

// CheckTunnelHealth inspects the WireGuard device identified by deviceName and
// returns an error if any peer's last handshake is older than maxHandshakeAge,
// or if no peers are configured. Returns nil when all peers are healthy.
func CheckTunnelHealth(deviceName string, maxHandshakeAge time.Duration) error {
	client, err := newClient()
	if err != nil {
		return fmt.Errorf("wgctrl init: %w", err)
	}
	defer client.Close()

	return checkTunnelHealthWithClient(client, deviceName, maxHandshakeAge)
}

// checkTunnelHealthWithClient is an internal function that accepts an existing
// client. Used for testing.
func checkTunnelHealthWithClient(client wgClient, deviceName string, maxHandshakeAge time.Duration) error {
	th := getTunnelHealthWithClient(client, deviceName, maxHandshakeAge)
	if !th.Healthy {
		return errors.New(th.Error)
	}
	return nil
}

// GetTunnelHealth returns a structured TunnelHealth report for the given device.
// Unlike CheckTunnelHealth which returns only an error, this provides per-peer
// detail useful for monitoring dashboards.
func GetTunnelHealth(deviceName string, maxHandshakeAge time.Duration) TunnelHealth {
	client, err := newClient()
	if err != nil {
		return TunnelHealth{
			DeviceName: deviceName,
			Healthy:    false,
			Error:      fmt.Sprintf("wgctrl init: %v", err),
		}
	}
	defer client.Close()

	return getTunnelHealthWithClient(client, deviceName, maxHandshakeAge)
}

func getTunnelHealthWithClient(client wgClient, deviceName string, maxHandshakeAge time.Duration) TunnelHealth {
	device, err := client.Device(deviceName)
	if err != nil {
		return TunnelHealth{
			DeviceName: deviceName,
			Healthy:    false,
			Error:      fmt.Sprintf("get device %s: %v", deviceName, err),
		}
	}

	if len(device.Peers) == 0 {
		return TunnelHealth{
			DeviceName: deviceName,
			Healthy:    false,
			Error:      fmt.Sprintf("no peers configured on %s", deviceName),
		}
	}

	th := TunnelHealth{
		DeviceName: deviceName,
		Healthy:    true,
	}

	for _, peer := range device.Peers {
		ph := PeerHealth{
			PublicKey: peer.PublicKey.String(),
		}

		if peer.LastHandshakeTime.IsZero() {
			ph.Healthy = false
			th.Healthy = false
			if th.Error == "" {
				th.Error = fmt.Sprintf("peer %s: no handshake completed", shortPubKey(ph.PublicKey))
			}
		} else {
			ph.HandshakeAge = time.Since(peer.LastHandshakeTime)
			ph.Healthy = ph.HandshakeAge <= maxHandshakeAge
			if !ph.Healthy {
				th.Healthy = false
				if th.Error == "" {
					th.Error = fmt.Sprintf("peer %s: handshake too old (%s)",
						shortPubKey(ph.PublicKey), ph.HandshakeAge.Round(time.Second))
				}
			}
		}

		th.Peers = append(th.Peers, ph)
	}

	return th
}

func shortPubKey(key string) string {
	if len(key) <= 16 {
		return key
	}
	return key[:16]
}
