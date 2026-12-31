// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package compose

import (
	"fmt"
	"os"
	"strings"

	"github.com/darkpipe/darkpipe/deploy/setup/pkg/config"
	"gopkg.in/yaml.v3"
)

type serviceEntry struct {
	name    string
	service *ComposeService
}

// canonicalTopology returns the ordered list of services for cfg so that
// service selection and volume registration share a single source of truth.
func canonicalTopology(cfg *config.Config) []serviceEntry {
	entries := []serviceEntry{
		{name: "relay", service: cloudRelayService(cfg)},
	}

	switch cfg.MailServer {
	case "stalwart":
		entries = append(entries, serviceEntry{name: "stalwart", service: stalwartService(cfg)})
	case "maddy":
		entries = append(entries, serviceEntry{name: "maddy", service: maddyService(cfg)})
	case "postfix-dovecot":
		entries = append(entries, serviceEntry{name: "postfix-dovecot", service: postfixDovecotService(cfg)})
	}

	needsCaddy := false
	switch cfg.Webmail {
	case "roundcube":
		entries = append(entries, serviceEntry{name: "roundcube", service: roundcubeService(cfg)})
		needsCaddy = true
	case "snappymail":
		entries = append(entries, serviceEntry{name: "snappymail", service: snappymailService(cfg)})
		needsCaddy = true
	}

	if cfg.Calendar == "radicale" {
		entries = append(entries, serviceEntry{name: "radicale", service: radicaleService(cfg)})
		needsCaddy = true
	}

	if needsCaddy {
		entries = append(entries, serviceEntry{name: "caddy", service: caddyService(cfg)})
	}

	entries = append(entries,
		serviceEntry{name: "rspamd", service: rspamdService()},
		serviceEntry{name: "redis", service: redisService()},
		serviceEntry{name: "profile-server", service: profileServerService(cfg)},
	)

	return entries
}

// buildComposeFile assembles the canonical ComposeFile for cfg.
func buildComposeFile(cfg *config.Config) *ComposeFile {
	cf := &ComposeFile{
		Version:  "3.8",
		Services: make(map[string]*ComposeService),
		Networks: map[string]*ComposeNetwork{
			"darkpipe": {Driver: "bridge"},
		},
		Volumes: make(map[string]*ComposeVolume),
		Secrets: map[string]*ComposeSecret{
			"admin_password":   {File: "./secrets/admin_password.txt"},
			"dkim_private_key": {File: "./secrets/dkim_private_key.pem"},
		},
	}

	for _, entry := range canonicalTopology(cfg) {
		cf.Services[entry.name] = entry.service
		for _, vol := range entry.service.Volumes {
			if name := namedVolume(vol); name != "" {
				cf.Volumes[name] = &ComposeVolume{Driver: "local"}
			}
		}
	}

	return cf
}

// namedVolume extracts the volume name from a Docker volume mount spec
// ("name:/container/path[:opts]"), returning "" for bind mounts ("./...").
func namedVolume(spec string) string {
	src, _, ok := strings.Cut(spec, ":")
	if !ok || src == "" || strings.HasPrefix(src, ".") || strings.HasPrefix(src, "/") {
		return ""
	}
	return src
}

// Render marshals the docker-compose.yml content for cfg in memory.
func Render(cfg *config.Config) ([]byte, error) {
	cf := buildComposeFile(cfg)
	data, err := yaml.Marshal(cf)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal compose file: %w", err)
	}
	return data, nil
}

// Generate creates a docker-compose.yml file based on the configuration
func Generate(cfg *config.Config, outputPath string) error {
	data, err := Render(cfg)
	if err != nil {
		return err
	}

	if err := os.WriteFile(outputPath, data, 0644); err != nil {
		return fmt.Errorf("failed to write compose file: %w", err)
	}

	return nil
}
