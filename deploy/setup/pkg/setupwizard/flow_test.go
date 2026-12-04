// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package setupwizard

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/darkpipe/darkpipe/deploy/setup/pkg/config"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/validate"
)

func TestIsQuickSetupMode(t *testing.T) {
	if !isQuickSetupMode(quickSetupMode) {
		t.Fatal("quick setup mode should be quick")
	}
	if isQuickSetupMode(advancedSetupMode) {
		t.Fatal("advanced setup mode should not be quick")
	}
}

func TestCalendarOptionsForStalwart(t *testing.T) {
	cfg := &config.Config{
		MailServer: "stalwart",
		Calendar:   "builtin",
	}

	options := calendarOptions(cfg)
	want := []string{"none", "radicale", "builtin"}
	if !sameStrings(options, want) {
		t.Fatalf("calendar options = %v, want %v", options, want)
	}
	if cfg.Calendar != "builtin" {
		t.Fatalf("calendar = %q, want builtin", cfg.Calendar)
	}
}

func TestCalendarOptionsForNonStalwart(t *testing.T) {
	cfg := &config.Config{
		MailServer: "maddy",
		Calendar:   "builtin",
	}

	options := calendarOptions(cfg)
	want := []string{"none", "radicale"}
	if !sameStrings(options, want) {
		t.Fatalf("calendar options = %v, want %v", options, want)
	}
	if cfg.Calendar != "radicale" {
		t.Fatalf("calendar = %q, want radicale", cfg.Calendar)
	}
}

func TestSetupCompleteMessage(t *testing.T) {
	message := setupCompleteMessage("example.com", "secret-24-char-password!")

	if !strings.Contains(message, "dns-setup --domain example.com") {
		t.Fatalf("message should include DNS setup command, got %q", message)
	}
	if strings.Contains(message, "darkpipe-dns-setup") {
		t.Fatalf("message should not reference old darkpipe-dns-setup name, got %q", message)
	}
	if !strings.Contains(message, "secret-24-char-password!") {
		t.Fatalf("message should include generated admin password, got %q", message)
	}
	if !strings.Contains(message, "docker compose up -d") {
		t.Fatalf("message should include compose start command, got %q", message)
	}
}

func sameStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

type stubPrompter struct {
	inputs   map[string]string
	selects  map[string]string
	confirms map[string]bool
}

func (s *stubPrompter) Input(message, defaultVal string, validateFn func(string) error) (string, error) {
	val, ok := s.inputs[message]
	if !ok {
		val = defaultVal
	}
	if validateFn != nil {
		if err := validateFn(val); err != nil {
			return "", err
		}
	}
	return val, nil
}

func (s *stubPrompter) Select(message string, options []string, defaultVal string, descFn func(string, int) string) (string, error) {
	if val, ok := s.selects[message]; ok {
		return val, nil
	}
	if defaultVal != "" {
		return defaultVal, nil
	}
	if len(options) > 0 {
		return options[0], nil
	}
	return "", fmt.Errorf("no option for %q", message)
}

func (s *stubPrompter) Confirm(message string, defaultVal bool) (bool, error) {
	if val, ok := s.confirms[message]; ok {
		return val, nil
	}
	return defaultVal, nil
}

func TestPrepare_FreshDir(t *testing.T) {
	dir := t.TempDir()
	cfg, existing, err := Prepare(dir)
	if err != nil {
		t.Fatalf("Prepare() failed: %v", err)
	}
	if existing {
		t.Fatal("existing should be false in empty dir")
	}
	if cfg.Version != config.CurrentVersion {
		t.Errorf("Version = %q, want %q", cfg.Version, config.CurrentVersion)
	}
}

func TestPrepare_ExistingConfigMigrates(t *testing.T) {
	dir := t.TempDir()
	oldCfg := config.DefaultConfig()
	oldCfg.Version = "0.9.0"
	oldCfg.MailDomain = "old.example.com"
	oldCfg.RelayHostname = "relay.old.example.com"
	oldCfg.AdminEmail = "admin@old.example.com"
	if err := config.SaveConfig(oldCfg, filepath.Join(dir, config.ConfigFile)); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}

	cfg, existing, err := Prepare(dir)
	if err != nil {
		t.Fatalf("Prepare() failed: %v", err)
	}
	if !existing {
		t.Fatal("existing should be true")
	}
	if cfg.Version != config.CurrentVersion {
		t.Errorf("Version = %q, want %q", cfg.Version, config.CurrentVersion)
	}
	if cfg.MailDomain != "old.example.com" {
		t.Errorf("MailDomain = %q, want old.example.com", cfg.MailDomain)
	}
}

func TestApply_ValidatesBeforeWriting(t *testing.T) {
	dir := t.TempDir()
	cfg := config.DefaultConfig() // missing MailDomain, RelayHostname, AdminEmail

	_, err := Apply(cfg, ApplyOptions{WorkDir: dir})
	if err == nil {
		t.Fatal("Apply() should fail for invalid config")
	}

	for _, rel := range []string{config.SecretsDir, "docker-compose.yml", config.ConfigFile, ".darkpipe-configured"} {
		if _, statErr := os.Stat(filepath.Join(dir, rel)); !os.IsNotExist(statErr) {
			t.Errorf("%s should not exist when Apply validation fails", rel)
		}
	}
}

func TestApply_WritesAllArtifacts(t *testing.T) {
	dir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.MailDomain = "example.com"
	cfg.RelayHostname = "relay.example.com"
	cfg.AdminEmail = "admin@example.com"

	res, err := Apply(cfg, ApplyOptions{WorkDir: dir})
	if err != nil {
		t.Fatalf("Apply() failed: %v", err)
	}
	if res.AdminPassword == "" {
		t.Error("AdminPassword should not be empty")
	}

	for _, path := range []string{res.SecretsDir, res.ComposePath, res.ConfigPath, res.MarkerPath} {
		if _, statErr := os.Stat(path); statErr != nil {
			t.Errorf("expected artifact %s to exist: %v", path, statErr)
		}
	}
}

func TestFlowRun_QuickMode(t *testing.T) {
	dir := t.TempDir()
	prompter := &stubPrompter{
		inputs: map[string]string{
			"Primary mail domain:":                               "example.com",
			"Cloud relay hostname (must have port 25 open):": "relay.example.com",
			"Admin email address:":                               "admin@example.com",
		},
		selects: map[string]string{
			"Setup mode:": quickSetupMode,
		},
		confirms: map[string]bool{
			"Proceed with this configuration?": true,
		},
	}
	checker := &validate.Checker{
		DNSServers: []string{"127.0.0.1:0"},
		Timeout:    50 * time.Millisecond,
	}

	flow := NewFlowWithDeps(prompter, checker, dir)
	if err := flow.Run(); err != nil {
		t.Fatalf("Flow.Run() failed: %v", err)
	}

	loaded, err := config.LoadConfig(filepath.Join(dir, config.ConfigFile))
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if loaded.MailDomain != "example.com" || loaded.RelayHostname != "relay.example.com" {
		t.Errorf("unexpected loaded config: %+v", loaded)
	}
	if _, err := os.Stat(filepath.Join(dir, ".darkpipe-configured")); err != nil {
		t.Errorf("marker file missing: %v", err)
	}
}

func TestFlowRun_CancelledConfirmDoesNotWrite(t *testing.T) {
	dir := t.TempDir()
	prompter := &stubPrompter{
		inputs: map[string]string{
			"Primary mail domain:":                               "example.com",
			"Cloud relay hostname (must have port 25 open):": "relay.example.com",
			"Admin email address:":                               "admin@example.com",
		},
		selects: map[string]string{
			"Setup mode:": quickSetupMode,
		},
		confirms: map[string]bool{
			"Proceed with this configuration?": false,
		},
	}
	checker := &validate.Checker{
		DNSServers: []string{"127.0.0.1:0"},
		Timeout:    50 * time.Millisecond,
	}

	flow := NewFlowWithDeps(prompter, checker, dir)
	if err := flow.Run(); err != nil {
		t.Fatalf("Flow.Run() failed: %v", err)
	}

	if _, err := os.Stat(filepath.Join(dir, config.ConfigFile)); !os.IsNotExist(err) {
		t.Errorf("config file should not be written when setup is cancelled")
	}
}
