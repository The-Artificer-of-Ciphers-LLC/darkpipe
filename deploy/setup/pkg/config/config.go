// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package config

import (
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	// CurrentVersion is the schema version for configuration
	CurrentVersion = "1"

	// ConfigFile is the default configuration file name
	ConfigFile = ".darkpipe.yml"

	// SecretsDir is the directory for Docker secrets
	SecretsDir = "secrets"
)

// Config represents the DarkPipe setup configuration
type Config struct {
	Version       string   `yaml:"version"`        // Schema version for migration
	MailDomain    string   `yaml:"mail_domain"`    // Primary mail domain (e.g., example.com)
	RelayHostname string   `yaml:"relay_hostname"` // Cloud relay FQDN (e.g., relay.example.com)
	MailServer    string   `yaml:"mail_server"`    // stalwart|maddy|postfix-dovecot
	Webmail       string   `yaml:"webmail"`        // none|roundcube|snappymail
	Calendar      string   `yaml:"calendar"`       // none|radicale|builtin
	AdminEmail    string   `yaml:"admin_email"`    // Admin email address
	ExtraDomains  []string `yaml:"extra_domains"`  // Additional mail domains
	Transport     string   `yaml:"transport"`      // wireguard|mtls
	QueueEnabled  bool     `yaml:"queue_enabled"`  // Enable message queuing
	StrictMode    bool     `yaml:"strict_mode"`    // TLS strict mode
}

// DefaultConfig returns a configuration with opinionated defaults
func DefaultConfig() *Config {
	return &Config{
		Version:      CurrentVersion,
		MailServer:   "stalwart",
		Webmail:      "snappymail",
		Calendar:     "builtin",
		Transport:    "wireguard",
		QueueEnabled: true,
		StrictMode:   false,
		ExtraDomains: []string{},
	}
}

// LoadConfig loads configuration from a YAML file
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	var config Config
	if err := yaml.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("failed to parse config file: %w", err)
	}

	return &config, nil
}

// SaveConfig saves configuration to a YAML file
func SaveConfig(config *Config, path string) error {
	data, err := yaml.Marshal(config)
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}

	if err := os.WriteFile(path, data, 0644); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}

	return nil
}

// NeedsMigration reports whether the config version is older than CurrentVersion.
func (c *Config) NeedsMigration() bool {
	if c == nil {
		return false
	}
	cmp, err := compareVersions(c.Version, CurrentVersion)
	if err != nil {
		return false
	}
	return cmp < 0
}

// Migrate upgrades the configuration in place to CurrentVersion.
func (c *Config) Migrate() error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	if !c.NeedsMigration() {
		return nil
	}

	log.Printf("Migrating configuration from version %s to %s", c.Version, CurrentVersion)
	c.Version = CurrentVersion
	log.Printf("Migration complete: now at version %s", c.Version)

	return nil
}

// Validate checks that all required fields and component combinations are valid.
func (c *Config) Validate() error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}

	if c.Version != CurrentVersion {
		return fmt.Errorf("config version mismatch: expected %s, got %s", CurrentVersion, c.Version)
	}

	if c.MailDomain == "" {
		return fmt.Errorf("mail_domain is required")
	}

	if c.RelayHostname == "" {
		return fmt.Errorf("relay_hostname is required")
	}

	if c.AdminEmail == "" {
		return fmt.Errorf("admin_email is required")
	}

	validMailServers := map[string]bool{"stalwart": true, "maddy": true, "postfix-dovecot": true}
	if !validMailServers[c.MailServer] {
		return fmt.Errorf("invalid mail_server: %s (must be stalwart, maddy, or postfix-dovecot)", c.MailServer)
	}

	validWebmail := map[string]bool{"none": true, "roundcube": true, "snappymail": true}
	if !validWebmail[c.Webmail] {
		return fmt.Errorf("invalid webmail: %s (must be none, roundcube, or snappymail)", c.Webmail)
	}

	validCalendar := map[string]bool{"none": true, "radicale": true, "builtin": true}
	if !validCalendar[c.Calendar] {
		return fmt.Errorf("invalid calendar: %s (must be none, radicale, or builtin)", c.Calendar)
	}

	if c.Calendar == "builtin" && c.MailServer != "stalwart" {
		return fmt.Errorf("builtin calendar only available with Stalwart mail server")
	}

	validTransport := map[string]bool{"wireguard": true, "mtls": true}
	if !validTransport[c.Transport] {
		return fmt.Errorf("invalid transport: %s (must be wireguard or mtls)", c.Transport)
	}

	return nil
}

func compareVersions(a, b string) (int, error) {
	pa, err := parseVersionParts(a)
	if err != nil {
		return 0, err
	}
	pb, err := parseVersionParts(b)
	if err != nil {
		return 0, err
	}

	maxLen := len(pa)
	if len(pb) > maxLen {
		maxLen = len(pb)
	}

	for i := 0; i < maxLen; i++ {
		var va, vb int
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va < vb {
			return -1, nil
		}
		if va > vb {
			return 1, nil
		}
	}

	return 0, nil
}

func parseVersionParts(v string) ([]int, error) {
	s := strings.TrimSpace(v)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if s == "" {
		return []int{0}, nil
	}

	// Strip optional prerelease/build metadata (e.g., 1.2.3-rc1 or 1.2.3+meta)
	if idx := strings.IndexAny(s, "-+"); idx >= 0 {
		s = s[:idx]
	}

	rawParts := strings.Split(s, ".")
	parts := make([]int, len(rawParts))
	for i, part := range rawParts {
		if part == "" {
			return nil, fmt.Errorf("invalid version %q", v)
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("invalid version %q", v)
		}
		parts[i] = n
	}

	return parts, nil
}
