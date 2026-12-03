// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package authpolicy

import (
	"errors"
	"testing"
)

func TestDefaultModuleVerify(t *testing.T) {
	mod := New(Config{AdminUser: "admin@example.com", AdminPass: "s3cr3t"})

	if user, err := mod.Verify("admin@example.com", "s3cr3t", true); err != nil || user != "admin@example.com" {
		t.Fatalf("Verify valid = (%q, %v), want (admin@example.com, nil)", user, err)
	}

	if _, err := mod.Verify("admin@example.com", "wrong", false); !errors.Is(err, ErrUnauthorized{}) {
		t.Fatalf("Verify wrong pass = %v, want ErrUnauthorized", err)
	}

	if _, err := mod.Verify("other@example.com", "s3cr3t", false); !errors.Is(err, ErrUnauthorized{}) {
		t.Fatalf("Verify wrong user = %v, want ErrUnauthorized", err)
	}

	if _, err := mod.Verify("admin", "s3cr3t", true); err == nil {
		t.Fatal("Verify non-email with requireEmailUsername=true succeeded, want ErrPolicyViolation")
	}

	unconfigured := New(Config{})
	if _, err := unconfigured.Verify("admin", "s3cr3t", false); err == nil {
		t.Fatal("Verify unconfigured succeeded, want ErrMisconfigured")
	}
}
