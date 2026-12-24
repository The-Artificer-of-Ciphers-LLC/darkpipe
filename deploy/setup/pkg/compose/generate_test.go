// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package compose

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/darkpipe/darkpipe/deploy/setup/pkg/config"
	"gopkg.in/yaml.v3"
)

func testConfig(mailServer, webmail, calendar string) *config.Config {
	return &config.Config{
		Version:       config.CurrentVersion,
		MailDomain:    "example.com",
		RelayHostname: "relay.example.com",
		MailServer:    mailServer,
		Webmail:       webmail,
		Calendar:      calendar,
		AdminEmail:    "admin@example.com",
		Transport:     "wireguard",
		QueueEnabled:  true,
		StrictMode:    true,
	}
}

func generateAndParse(t *testing.T, cfg *config.Config) (*ComposeFile, string) {
	t.Helper()
	outPath := filepath.Join(t.TempDir(), "docker-compose.yml")
	if err := Generate(cfg, outPath); err != nil {
		t.Fatalf("Generate() failed: %v", err)
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("ReadFile() failed: %v", err)
	}

	var parsed ComposeFile
	if err := yaml.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("yaml.Unmarshal() failed: %v", err)
	}

	return &parsed, string(raw)
}

func TestGenerateLowercaseGHCRImages(t *testing.T) {
	variants := []struct {
		mailServer string
		expected   string
	}{
		{"stalwart", "ghcr.io/the-artificer-of-ciphers-llc/darkpipe/home-stalwart:${VERSION:-latest}"},
		{"maddy", "ghcr.io/the-artificer-of-ciphers-llc/darkpipe/home-maddy:${VERSION:-latest}"},
		{"postfix-dovecot", "ghcr.io/the-artificer-of-ciphers-llc/darkpipe/home-postfix-dovecot:${VERSION:-latest}"},
	}

	for _, v := range variants {
		t.Run(v.mailServer, func(t *testing.T) {
			cfg := testConfig(v.mailServer, "snappymail", "radicale")
			cf, raw := generateAndParse(t, cfg)

			if strings.Contains(raw, "The-Artificer-of-Ciphers-LLC") {
				t.Fatalf("generated compose contains uppercase GHCR owner")
			}

			if got := cf.Services["relay"].Image; got != "ghcr.io/the-artificer-of-ciphers-llc/darkpipe/cloud-relay:${VERSION:-latest}" {
				t.Errorf("relay image = %q, want lowercase ghcr.io ref", got)
			}
			if got := cf.Services[v.mailServer].Image; got != v.expected {
				t.Errorf("%s image = %q, want %q", v.mailServer, got, v.expected)
			}
			if got := cf.Services["profile-server"].Image; got != "ghcr.io/the-artificer-of-ciphers-llc/darkpipe/home-profile-server:${VERSION:-latest}" {
				t.Errorf("profile-server image = %q, want lowercase ghcr.io ref", got)
			}
		})
	}
}

func TestGenerateHardeningM002(t *testing.T) {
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
		name := c.mailServer + "-" + c.webmail + "-" + c.calendar
		t.Run(name, func(t *testing.T) {
			cf, _ := generateAndParse(t, testConfig(c.mailServer, c.webmail, c.calendar))

			for svcName, svc := range cf.Services {
				if len(svc.SecurityOpt) == 0 || svc.SecurityOpt[0] != "no-new-privileges:true" {
					t.Errorf("service %s missing security_opt no-new-privileges:true: %v", svcName, svc.SecurityOpt)
				}
				if len(svc.CapDrop) == 0 || svc.CapDrop[0] != "ALL" {
					t.Errorf("service %s missing cap_drop ALL: %v", svcName, svc.CapDrop)
				}
				// The upstream webmail images rewrite their own config files at
				// startup and don't start on a read-only root filesystem.
				if wantReadOnly := svcName != "roundcube" && svcName != "snappymail"; svc.ReadOnly != wantReadOnly {
					t.Errorf("service %s: read_only = %v, want %v", svcName, svc.ReadOnly, wantReadOnly)
				}
				if len(svc.Tmpfs) == 0 {
					t.Errorf("service %s must define tmpfs mounts", svcName)
				}
			}

			if rad, ok := cf.Services["radicale"]; ok && !rad.Init {
				t.Errorf("radicale must have init: true")
			}
		})
	}
}

func TestGenerateProfileServerMountsAndEnvVars(t *testing.T) {
	// Stalwart + Roundcube
	cf1, _ := generateAndParse(t, testConfig("stalwart", "roundcube", "builtin"))

	if _, ok := cf1.Services["profile-server"]; !ok {
		t.Fatalf("profile-server service missing")
	}
	ps := cf1.Services["profile-server"]
	if ps.Environment["MAIL_HOSTNAME"] != "mail.example.com" {
		t.Errorf("profile-server MAIL_HOSTNAME = %q, want mail.example.com", ps.Environment["MAIL_HOSTNAME"])
	}
	if ps.Environment["MAIL_SERVER_TYPE"] != "stalwart" {
		t.Errorf("profile-server MAIL_SERVER_TYPE = %q, want stalwart", ps.Environment["MAIL_SERVER_TYPE"])
	}
	if _, ok := cf1.Volumes["profile-data"]; !ok {
		t.Errorf("profile-data volume missing")
	}
	if _, ok := cf1.Volumes["monitoring-data"]; !ok {
		t.Errorf("monitoring-data volume missing")
	}

	// Relay env vars
	relay := cf1.Services["relay"]
	if relay.Environment["RELAY_STRICT_MODE"] != "true" {
		t.Errorf("relay RELAY_STRICT_MODE = %q, want true", relay.Environment["RELAY_STRICT_MODE"])
	}

	// Stalwart hostname & mounts
	stalwart := cf1.Services["stalwart"]
	if stalwart.Environment["MAIL_HOSTNAME"] != "mail.example.com" {
		t.Errorf("stalwart MAIL_HOSTNAME = %q, want mail.example.com", stalwart.Environment["MAIL_HOSTNAME"])
	}
	assertContainsPrefix(t, stalwart.Volumes, "mail-data:/var/lib/stalwart")

	// Roundcube mounts
	assertContainsPrefix(t, cf1.Services["roundcube"].Volumes, "./webmail/roundcube/config.inc.php:")

	// Rspamd env & mounts
	rspamd := cf1.Services["rspamd"]
	if _, ok := rspamd.Environment["DKIM_SELECTOR"]; !ok {
		t.Errorf("rspamd missing DKIM_SELECTOR env var")
	}
	assertContainsPrefix(t, rspamd.Volumes, "./spam-filter/rspamd/local.d:")
	assertContainsPrefix(t, rspamd.Volumes, "./spam-filter/rspamd/dkim-keys:")

	// Redis mounts
	assertContainsPrefix(t, cf1.Services["redis"].Volumes, "./spam-filter/redis/redis.conf:")

	// Caddy env & mounts
	caddy := cf1.Services["caddy"]
	for _, key := range []string{"HOME_DEVICE_IP", "WEBMAIL_DOMAINS", "AUTOCONFIG_DOMAINS", "AUTODISCOVER_DOMAINS"} {
		if _, ok := caddy.Environment[key]; !ok {
			t.Errorf("caddy missing env var %s", key)
		}
	}
	assertContainsPrefix(t, caddy.Volumes, "./caddy/Caddyfile:")

	// Maddy + SnappyMail + Radicale
	cf2, _ := generateAndParse(t, testConfig("maddy", "snappymail", "radicale"))
	if cf2.Services["maddy"].Environment["MAIL_HOSTNAME"] != "mail.example.com" {
		t.Errorf("maddy MAIL_HOSTNAME = %q, want mail.example.com", cf2.Services["maddy"].Environment["MAIL_HOSTNAME"])
	}
	assertContainsPrefix(t, cf2.Services["maddy"].Volumes, "./maddy/maddy.conf:/etc/maddy-defaults/maddy.conf")
	assertContainsPrefix(t, cf2.Services["maddy"].Volumes, "./spam-filter/rspamd/dkim-keys:/etc/darkpipe-dkim:ro")
	assertContainsPrefix(t, cf2.Services["maddy"].Tmpfs, "/etc/maddy")
	assertContainsPrefix(t, cf2.Services["maddy"].GroupAdd, "11333")
	if cf2.Services["maddy"].Environment["DKIM_SELECTOR"] == "" {
		t.Errorf("maddy DKIM_SELECTOR is not set")
	}
	assertContainsPrefix(t, cf2.Services["snappymail"].Volumes, "./webmail/snappymail/domains/default.json:")
	assertContainsPrefix(t, cf2.Services["radicale"].Volumes, "./caldav-carddav/radicale/config:")
	if cf2.Services["radicale"].Environment["RADICALE_CONFIG"] != "/config/config" {
		t.Errorf("radicale RADICALE_CONFIG = %q, want /config/config", cf2.Services["radicale"].Environment["RADICALE_CONFIG"])
	}

	// Postfix+Dovecot
	cf3, _ := generateAndParse(t, testConfig("postfix-dovecot", "none", "none"))
	if cf3.Services["postfix-dovecot"].Environment["MAIL_HOSTNAME"] != "mail.example.com" {
		t.Errorf("postfix-dovecot MAIL_HOSTNAME = %q, want mail.example.com", cf3.Services["postfix-dovecot"].Environment["MAIL_HOSTNAME"])
	}
	assertContainsPrefix(t, cf3.Services["postfix-dovecot"].Volumes, "./postfix-dovecot/postfix/vmailbox:")
}

func TestGenerateHealthchecksUseCMDShell(t *testing.T) {
	cf1, _ := generateAndParse(t, testConfig("stalwart", "roundcube", "radicale"))
	cf2, _ := generateAndParse(t, testConfig("maddy", "snappymail", "none"))

	checks := map[string]*ComposeHealthCheck{
		"roundcube":      cf1.Services["roundcube"].HealthCheck,
		"radicale":       cf1.Services["radicale"].HealthCheck,
		"caddy":          cf1.Services["caddy"].HealthCheck,
		"profile-server": cf1.Services["profile-server"].HealthCheck,
		"snappymail":     cf2.Services["snappymail"].HealthCheck,
	}

	for name, hc := range checks {
		if hc == nil || len(hc.Test) < 2 {
			t.Fatalf("%s healthcheck missing or malformed: %+v", name, hc)
		}
		if hc.Test[0] != "CMD-SHELL" {
			t.Errorf("%s healthcheck test[0] = %q, want CMD-SHELL", name, hc.Test[0])
		}
	}
}

func TestGenerateNoPort25Collision(t *testing.T) {
	for _, mailServer := range []string{"stalwart", "maddy", "postfix-dovecot"} {
		t.Run(mailServer, func(t *testing.T) {
			cf, _ := generateAndParse(t, testConfig(mailServer, "snappymail", "radicale"))

			// Track host port 25 bindings per profile (empty profile key means always active).
			port25ByProfile := make(map[string][]string)
			for svcName, svc := range cf.Services {
				binds25 := false
				for _, p := range svc.Ports {
					if strings.HasPrefix(p, "25:") {
						binds25 = true
						break
					}
				}
				if !binds25 {
					continue
				}
				if len(svc.Profiles) == 0 {
					port25ByProfile[""] = append(port25ByProfile[""], svcName)
				} else {
					for _, prof := range svc.Profiles {
						port25ByProfile[prof] = append(port25ByProfile[prof], svcName)
					}
				}
			}

			if len(port25ByProfile[""]) > 0 && len(port25ByProfile) > 1 {
				t.Errorf("unprofiled service(s) %v bind port 25 alongside profiled services %v", port25ByProfile[""], port25ByProfile)
			}
			for prof, svcs := range port25ByProfile {
				if len(svcs) > 1 {
					t.Errorf("port 25 collision in profile %q: services %v", prof, svcs)
				}
			}
		})
	}
}

func assertContainsPrefix(t *testing.T, items []string, prefix string) {
	t.Helper()
	for _, item := range items {
		if strings.HasPrefix(item, prefix) {
			return
		}
	}
	t.Errorf("expected slice %v to contain an item with prefix %q", items, prefix)
}
