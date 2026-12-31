// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package compose

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func loadReferenceCompose(t *testing.T, relPath string) *ComposeFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Clean(relPath))
	if err != nil {
		t.Fatalf("read reference compose %s: %v", relPath, err)
	}
	var cf ComposeFile
	if err := yaml.Unmarshal(raw, &cf); err != nil {
		t.Fatalf("unmarshal reference compose %s: %v", relPath, err)
	}
	return &cf
}

func renderAndParse(t *testing.T, mailServer, webmail, calendar string) (*ComposeFile, []byte) {
	t.Helper()
	raw, err := Render(testConfig(mailServer, webmail, calendar))
	if err != nil {
		t.Fatalf("Render(%s, %s, %s) failed: %v", mailServer, webmail, calendar, err)
	}
	var cf ComposeFile
	if err := yaml.Unmarshal(raw, &cf); err != nil {
		t.Fatalf("unmarshal rendered compose failed: %v", err)
	}
	return &cf, raw
}

func TestDependsOnYAMLForms(t *testing.T) {
	cf, raw := renderAndParse(t, "stalwart", "roundcube", "builtin")

	stalwart := cf.Services["stalwart"]
	if cond, ok := stalwart.DependsOn.Condition("rspamd"); !ok || cond != "service_healthy" {
		t.Fatalf("stalwart depends_on rspamd = (%q, %v), want (\"service_healthy\", true)", cond, ok)
	}
	if !strings.Contains(string(raw), "condition: service_healthy") {
		t.Errorf("rendered YAML missing condition: service_healthy")
	}

	rspamd := cf.Services["rspamd"]
	if !rspamd.DependsOn.Has("redis") {
		t.Fatalf("rspamd depends_on missing redis: %+v", rspamd.DependsOn)
	}
	if _, ok := rspamd.DependsOn.Condition("redis"); ok {
		t.Errorf("rspamd depends_on redis should be short-form string list, got condition map")
	}
}

func TestCanonicalTopologyParityWithReferenceCompose(t *testing.T) {
	homeRef := loadReferenceCompose(t, "../../../../home-device/docker-compose.yml")
	relayRef := loadReferenceCompose(t, "../../../../cloud-relay/docker-compose.yml")

	refServices := make(map[string]*ComposeService)
	for name, svc := range homeRef.Services {
		refServices[name] = svc
	}
	for name, svc := range relayRef.Services {
		refServices[name] = svc
	}

	// Secret-backed services use ADMIN_PASSWORD_FILE in generated compose
	// instead of plaintext ADMIN_PASSWORD.
	secretPasswordServices := map[string]bool{
		"stalwart":        true,
		"postfix-dovecot": true,
	}

	combos := []struct {
		mailServer string
		webmail    string
		calendar   string
	}{
		{"stalwart", "roundcube", "builtin"},
		{"maddy", "snappymail", "radicale"},
		{"postfix-dovecot", "none", "radicale"},
	}

	for _, c := range combos {
		t.Run(c.mailServer+"-"+c.webmail+"-"+c.calendar, func(t *testing.T) {
			cf, _ := renderAndParse(t, c.mailServer, c.webmail, c.calendar)

			for name, genSvc := range cf.Services {
				refSvc, ok := refServices[name]
				if !ok {
					t.Fatalf("generated service %q not found in reference compose files", name)
				}

				// Hardening parity
				if !slices.Equal(genSvc.SecurityOpt, refSvc.SecurityOpt) {
					t.Errorf("%s security_opt = %v, want %v", name, genSvc.SecurityOpt, refSvc.SecurityOpt)
				}
				if !slices.Equal(genSvc.CapDrop, refSvc.CapDrop) {
					t.Errorf("%s cap_drop = %v, want %v", name, genSvc.CapDrop, refSvc.CapDrop)
				}
				if genSvc.ReadOnly != refSvc.ReadOnly {
					t.Errorf("%s read_only = %v, want %v", name, genSvc.ReadOnly, refSvc.ReadOnly)
				}

				// Mounts parity: every reference volume mount must be present
				for _, refVol := range refSvc.Volumes {
					if !slices.Contains(genSvc.Volumes, refVol) {
						t.Errorf("%s missing reference volume mount %q (got %v)", name, refVol, genSvc.Volumes)
					}
				}

				// Named volumes must be declared in top-level volumes
				for _, vol := range genSvc.Volumes {
					if volName := namedVolume(vol); volName != "" {
						if _, ok := cf.Volumes[volName]; !ok {
							t.Errorf("%s references undeclared top-level volume %q", name, volName)
						}
					}
				}

				// Required env vars parity
				for envKey := range refSvc.Environment {
					if _, ok := genSvc.Environment[envKey]; ok {
						continue
					}
					if envKey == "ADMIN_PASSWORD" && secretPasswordServices[name] {
						if _, ok := genSvc.Environment["ADMIN_PASSWORD_FILE"]; ok {
							continue
						}
					}
					t.Errorf("%s missing reference env var %q", name, envKey)
				}
			}

			// Rspamd localhost port binding and selector-rendering command
			rspamd := cf.Services["rspamd"]
			if !slices.Contains(rspamd.Ports, "127.0.0.1:11334:11334") {
				t.Errorf("rspamd ports = %v, want 127.0.0.1:11334:11334", rspamd.Ports)
			}
			if !slices.Equal(rspamd.Command, refServices["rspamd"].Command) {
				t.Errorf("rspamd command mismatch:\ngot:  %v\nwant: %v", rspamd.Command, refServices["rspamd"].Command)
			}

			// Stalwart -> rspamd health depends_on
			if stalwart, ok := cf.Services["stalwart"]; ok {
				if cond, ok := stalwart.DependsOn.Condition("rspamd"); !ok || cond != "service_healthy" {
					t.Errorf("stalwart depends_on rspamd = (%q, %v), want (\"service_healthy\", true)", cond, ok)
				}
			}
		})
	}
}
