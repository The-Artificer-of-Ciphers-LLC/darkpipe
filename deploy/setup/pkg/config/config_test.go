package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultConfig_Values(t *testing.T) {
	cfg := DefaultConfig()

	if cfg.Version != CurrentVersion {
		t.Errorf("Version = %q, want %q", cfg.Version, CurrentVersion)
	}
	if cfg.MailServer != "stalwart" {
		t.Errorf("MailServer = %q, want %q", cfg.MailServer, "stalwart")
	}
	if cfg.Webmail != "snappymail" {
		t.Errorf("Webmail = %q, want %q", cfg.Webmail, "snappymail")
	}
	if cfg.Calendar != "builtin" {
		t.Errorf("Calendar = %q, want %q", cfg.Calendar, "builtin")
	}
	if cfg.Transport != "wireguard" {
		t.Errorf("Transport = %q, want %q", cfg.Transport, "wireguard")
	}
	if !cfg.QueueEnabled {
		t.Error("QueueEnabled should be true by default")
	}
	if cfg.StrictMode {
		t.Error("StrictMode should be false by default")
	}
	if cfg.ExtraDomains == nil {
		t.Error("ExtraDomains should not be nil")
	}
}

func TestSaveAndLoadConfig_RoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test-config.yml")

	original := DefaultConfig()
	original.MailDomain = "example.com"
	original.RelayHostname = "relay.example.com"
	original.AdminEmail = "admin@example.com"
	original.ExtraDomains = []string{"other.com", "third.com"}

	if err := SaveConfig(original, path); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}

	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	// Compare fields
	checks := []struct {
		field string
		got   string
		want  string
	}{
		{"Version", loaded.Version, original.Version},
		{"MailDomain", loaded.MailDomain, original.MailDomain},
		{"RelayHostname", loaded.RelayHostname, original.RelayHostname},
		{"MailServer", loaded.MailServer, original.MailServer},
		{"Webmail", loaded.Webmail, original.Webmail},
		{"Calendar", loaded.Calendar, original.Calendar},
		{"AdminEmail", loaded.AdminEmail, original.AdminEmail},
		{"Transport", loaded.Transport, original.Transport},
	}

	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.field, c.got, c.want)
		}
	}

	if loaded.QueueEnabled != original.QueueEnabled {
		t.Errorf("QueueEnabled = %v, want %v", loaded.QueueEnabled, original.QueueEnabled)
	}
	if loaded.StrictMode != original.StrictMode {
		t.Errorf("StrictMode = %v, want %v", loaded.StrictMode, original.StrictMode)
	}
	if len(loaded.ExtraDomains) != len(original.ExtraDomains) {
		t.Errorf("ExtraDomains length = %d, want %d", len(loaded.ExtraDomains), len(original.ExtraDomains))
	}
}

func TestLoadConfig_NonexistentFile(t *testing.T) {
	_, err := LoadConfig("/nonexistent/path/config.yml")
	if err == nil {
		t.Error("LoadConfig on nonexistent file should return error")
	}
}

func TestLoadConfig_InvalidYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.yml")

	if err := os.WriteFile(path, []byte("{{invalid yaml content"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	_, err := LoadConfig(path)
	if err == nil {
		t.Error("LoadConfig on invalid YAML should return error")
	}
}

func TestSaveConfig_CreatesFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "new-config.yml")

	cfg := DefaultConfig()
	if err := SaveConfig(cfg, path); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("saved config file not found: %v", err)
	}
	if info.Size() == 0 {
		t.Error("saved config file is empty")
	}
}

func validTestConfig() *Config {
	cfg := DefaultConfig()
	cfg.MailDomain = "example.com"
	cfg.RelayHostname = "relay.example.com"
	cfg.AdminEmail = "admin@example.com"
	return cfg
}

func TestConfigValidate_Valid(t *testing.T) {
	if err := validTestConfig().Validate(); err != nil {
		t.Fatalf("Validate() returned unexpected error: %v", err)
	}
}

func TestConfigValidate_Errors(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Config)
	}{
		{"missing mail_domain", func(c *Config) { c.MailDomain = "" }},
		{"missing relay_hostname", func(c *Config) { c.RelayHostname = "" }},
		{"missing admin_email", func(c *Config) { c.AdminEmail = "" }},
		{"invalid version", func(c *Config) { c.Version = "99" }},
		{"invalid mail_server", func(c *Config) { c.MailServer = "exim" }},
		{"invalid webmail", func(c *Config) { c.Webmail = "squirrelmail" }},
		{"invalid calendar", func(c *Config) { c.Calendar = "nextcloud" }},
		{"builtin calendar with maddy", func(c *Config) { c.MailServer = "maddy"; c.Calendar = "builtin" }},
		{"invalid transport", func(c *Config) { c.Transport = "openvpn" }},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validTestConfig()
			tc.mutate(cfg)
			if err := cfg.Validate(); err == nil {
				t.Errorf("Validate() expected error for %s, got nil", tc.name)
			}
		})
	}

	var nilCfg *Config
	if err := nilCfg.Validate(); err == nil {
		t.Error("(*Config)(nil).Validate() should return error")
	}
}

func TestConfigNeedsMigration_NumericSemver(t *testing.T) {
	tests := []struct {
		version string
		want    bool
	}{
		{"", true},
		{"0", true},
		{"0.9.0", true},
		{"v0.9", true},
		{"1", false},
		{"1.0.0", false},
		{"2", false},
		{"10", false},
		{"invalid", false},
	}

	for _, tc := range tests {
		cfg := &Config{Version: tc.version}
		if got := cfg.NeedsMigration(); got != tc.want {
			t.Errorf("NeedsMigration() for %q = %v, want %v", tc.version, got, tc.want)
		}
	}

	// Verify numeric comparison directly: "2" < "10" (unlike string comparison where "10" < "2")
	cmp, err := compareVersions("2", "10")
	if err != nil || cmp >= 0 {
		t.Errorf("compareVersions(\"2\", \"10\") = (%d, %v), want (<0, nil)", cmp, err)
	}
}

func TestConfigMigrate(t *testing.T) {
	cfg := validTestConfig()
	cfg.Version = "0.9.0"

	if err := cfg.Migrate(); err != nil {
		t.Fatalf("Migrate() failed: %v", err)
	}
	if cfg.Version != CurrentVersion {
		t.Errorf("Version after Migrate() = %q, want %q", cfg.Version, CurrentVersion)
	}
	if cfg.NeedsMigration() {
		t.Error("NeedsMigration() should be false after Migrate()")
	}
}
