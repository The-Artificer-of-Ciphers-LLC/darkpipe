// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package profileserver

import (
	"crypto/subtle"
	"fmt"
	"strings"
)

type authVerifier interface {
	Verify(username, password string, requireEmailUsername bool) (string, error)
}

type authConfig struct {
	AdminUser string
	AdminPass string
}

type errAuthUnauthorized struct{}

func (e errAuthUnauthorized) Error() string { return "unauthorized" }

type errAuthMisconfigured struct{ Reason string }

func (e errAuthMisconfigured) Error() string {
	return fmt.Sprintf("misconfigured auth policy: %s", e.Reason)
}

type errAuthPolicyViolation struct{ Reason string }

func (e errAuthPolicyViolation) Error() string { return fmt.Sprintf("policy violation: %s", e.Reason) }

type defaultAuthPolicy struct {
	cfg authConfig
}

func newAuthPolicy(cfg authConfig) authVerifier { return &defaultAuthPolicy{cfg: cfg} }

func (m *defaultAuthPolicy) Verify(username, password string, requireEmailUsername bool) (string, error) {
	if m.cfg.AdminUser == "" || m.cfg.AdminPass == "" {
		return "", errAuthMisconfigured{Reason: "admin credentials not configured"}
	}
	if requireEmailUsername && !strings.Contains(username, "@") {
		return "", errAuthPolicyViolation{Reason: "username must be an email address"}
	}
	userMatch := subtle.ConstantTimeCompare([]byte(username), []byte(m.cfg.AdminUser)) == 1
	passMatch := subtle.ConstantTimeCompare([]byte(password), []byte(m.cfg.AdminPass)) == 1
	if !userMatch || !passMatch {
		return "", errAuthUnauthorized{}
	}
	return username, nil
}
