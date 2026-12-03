// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package cert

import (
	"context"
	"fmt"
	"log"
	"time"
)

// CertInspector is seam for certificate state inspection.
type CertInspector interface {
	CheckCert(certPath string) (*CertInfo, error)
}

// Renewer is seam for renewal execution.
type Renewer interface {
	Renew(config RotatorConfig) error
}

// Reloader is seam for service reload execution.
type Reloader interface {
	ReloadServices() error
}

// RetryRenewer adapts existing RenewWithRetry fn to Renewer seam.
type RetryRenewer struct{}

func (RetryRenewer) Renew(config RotatorConfig) error { return RenewWithRetry(config) }

// LifecycleResult reports lifecycle step outcomes.
type LifecycleResult struct {
	Checked bool
	Renewed bool
	Reloaded bool
}

// LifecycleManager orchestrates check -> renew -> reload.
type LifecycleManager struct {
	watcher CertInspector
	renewer Renewer
	reloader Reloader
}

func NewLifecycleManager(watcher CertInspector, renewer Renewer, reloader Reloader) *LifecycleManager {
	return &LifecycleManager{watcher: watcher, renewer: renewer, reloader: reloader}
}

func (m *LifecycleManager) Run(certPath string, cfg RotatorConfig) (*LifecycleResult, error) {
	info, err := m.watcher.CheckCert(certPath)
	if err != nil {
		return nil, fmt.Errorf("check cert: %w", err)
	}
	res := &LifecycleResult{Checked: true}
	if !info.ShouldRenew {
		return res, nil
	}
	if err := m.renewer.Renew(cfg); err != nil {
		return res, fmt.Errorf("renew cert: %w", err)
	}
	res.Renewed = true
	if err := m.reloader.ReloadServices(); err != nil {
		return res, fmt.Errorf("reload services: %w", err)
	}
	res.Reloaded = true
	return res, nil
}

// RunAll executes LifecycleManager.Run across all provided certPaths,
// returning results and the first error encountered (if any).
func (m *LifecycleManager) RunAll(certPaths []string, cfgBuilder func(certPath string) RotatorConfig) ([]*LifecycleResult, error) {
	var firstErr error
	results := make([]*LifecycleResult, 0, len(certPaths))
	for _, path := range certPaths {
		var cfg RotatorConfig
		if cfgBuilder != nil {
			cfg = cfgBuilder(path)
		} else {
			cfg = RotatorConfig{CertPath: path}
		}
		res, err := m.Run(path, cfg)
		if res != nil {
			results = append(results, res)
		}
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("%s: %w", path, err)
		}
	}
	return results, firstErr
}

// StartLifecycleLoop periodically runs LifecycleManager for each certPath until ctx is cancelled.
func StartLifecycleLoop(ctx context.Context, mgr *LifecycleManager, certPaths []string, cfgBuilder func(certPath string) RotatorConfig, interval time.Duration) {
	if mgr == nil || len(certPaths) == 0 {
		return
	}
	if interval <= 0 {
		interval = 12 * time.Hour
	}

	runCycle := func() {
		for _, path := range certPaths {
			if ctx.Err() != nil {
				return
			}
			var cfg RotatorConfig
			if cfgBuilder != nil {
				cfg = cfgBuilder(path)
			} else {
				cfg = RotatorConfig{CertPath: path}
			}
			if _, err := mgr.Run(path, cfg); err != nil {
				log.Printf("cert lifecycle check failed for %s: %v", path, err)
			}
		}
	}

	runCycle()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runCycle()
		}
	}
}
