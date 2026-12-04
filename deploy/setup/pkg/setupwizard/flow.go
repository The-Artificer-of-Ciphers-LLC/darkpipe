// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package setupwizard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/AlecAivazis/survey/v2"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/compose"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/config"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/secrets"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/validate"
	"github.com/pterm/pterm"
)

const (
	quickSetupMode    = "Quick (recommended defaults)"
	advancedSetupMode = "Advanced (customize everything)"
)

// Prompter abstracts interactive prompts so Flow can be tested without a TTY.
type Prompter interface {
	Input(message, defaultVal string, validateFn func(string) error) (string, error)
	Select(message string, options []string, defaultVal string, descFn func(string, int) string) (string, error)
	Confirm(message string, defaultVal bool) (bool, error)
}

type surveyPrompter struct{}

func (p *surveyPrompter) Input(message, defaultVal string, validateFn func(string) error) (string, error) {
	prompt := &survey.Input{
		Message: message,
		Default: defaultVal,
	}
	var opts []survey.AskOpt
	if validateFn != nil {
		opts = append(opts, survey.WithValidator(func(val interface{}) error {
			return validateFn(val.(string))
		}))
	}
	var out string
	if err := survey.AskOne(prompt, &out, opts...); err != nil {
		return "", err
	}
	return out, nil
}

func (p *surveyPrompter) Select(message string, options []string, defaultVal string, descFn func(string, int) string) (string, error) {
	prompt := &survey.Select{
		Message:     message,
		Options:     options,
		Default:     defaultVal,
		Description: descFn,
	}
	var out string
	if err := survey.AskOne(prompt, &out); err != nil {
		return "", err
	}
	return out, nil
}

func (p *surveyPrompter) Confirm(message string, defaultVal bool) (bool, error) {
	prompt := &survey.Confirm{
		Message: message,
		Default: defaultVal,
	}
	var out bool
	if err := survey.AskOne(prompt, &out); err != nil {
		return false, err
	}
	return out, nil
}

// ApplyOptions configures where Apply writes generated setup artifacts.
type ApplyOptions struct {
	WorkDir string
}

// ApplyResult summarizes the artifacts written by Apply.
type ApplyResult struct {
	SecretsDir    string
	ComposePath   string
	ConfigPath    string
	MarkerPath    string
	AdminPassword string
}

// Flow orchestrates interactive setup behind one setup wizard Module.
type Flow struct {
	prompter Prompter
	checker  *validate.Checker
	workDir  string
}

// NewFlow creates a setup wizard flow with default interactive dependencies.
func NewFlow() *Flow {
	return NewFlowWithDeps(&surveyPrompter{}, validate.NewChecker(), ".")
}

// NewFlowWithDeps creates a setup wizard flow with explicit dependencies.
func NewFlowWithDeps(prompter Prompter, checker *validate.Checker, workDir string) *Flow {
	if prompter == nil {
		prompter = &surveyPrompter{}
	}
	if checker == nil {
		checker = validate.NewChecker()
	}
	if workDir == "" {
		workDir = "."
	}
	return &Flow{
		prompter: prompter,
		checker:  checker,
		workDir:  workDir,
	}
}

// Run executes the interactive setup wizard.
func (f *Flow) Run() error {
	pterm.DefaultHeader.WithFullWidth().Println("DarkPipe Setup Wizard")
	pterm.Info.Println("This wizard will help you configure DarkPipe mail server")
	fmt.Println()

	cfg, existing, err := Prepare(f.workDir)
	if err != nil {
		pterm.Warning.Printf("Failed to load existing config: %v\n", err)
		cfg = config.DefaultConfig()
	} else if existing {
		pterm.Info.Printf("Found existing configuration (version %s)\n", cfg.Version)
		upgrade, err := f.prompter.Confirm("Upgrade existing configuration?", true)
		if err != nil {
			pterm.Error.Println("Setup cancelled")
			return fmt.Errorf("setup cancelled: %w", err)
		}
		if !upgrade {
			pterm.Warning.Println("Using existing configuration without changes")
			return nil
		}
	}

	setupMode, err := f.prompter.Select(
		"Setup mode:",
		[]string{quickSetupMode, advancedSetupMode},
		quickSetupMode,
		nil,
	)
	if err != nil {
		pterm.Error.Println("Setup cancelled")
		return fmt.Errorf("setup cancelled: %w", err)
	}

	fmt.Println()
	pterm.DefaultSection.Println("Configuration")

	if err := f.askRequiredQuestions(cfg); err != nil {
		pterm.Error.Printf("Setup failed: %v\n", err)
		return fmt.Errorf("setup failed: %w", err)
	}

	if !isQuickSetupMode(setupMode) {
		if err := f.askAdvancedQuestions(cfg); err != nil {
			pterm.Error.Printf("Setup failed: %v\n", err)
			return fmt.Errorf("setup failed: %w", err)
		}
	}

	if err := cfg.Validate(); err != nil {
		pterm.Error.Printf("Configuration validation failed: %v\n", err)
		return fmt.Errorf("configuration validation failed: %w", err)
	}

	fmt.Println()
	pterm.DefaultSection.Println("Configuration Summary")
	displaySummary(cfg)

	proceed, err := f.prompter.Confirm("Proceed with this configuration?", true)
	if err != nil {
		pterm.Warning.Println("Setup cancelled")
		return fmt.Errorf("setup cancelled: %w", err)
	}
	if !proceed {
		pterm.Warning.Println("Setup cancelled")
		return nil
	}

	fmt.Println()
	pterm.DefaultSection.Println("Generating Configuration Files")
	progressbar, _ := pterm.DefaultProgressbar.WithTotal(4).WithTitle("Setup Progress").Start()

	result, err := Apply(cfg, ApplyOptions{WorkDir: f.workDir})
	if err != nil {
		if progressbar != nil {
			_, _ = progressbar.Stop()
		}
		pterm.Error.Printf("Failed to apply configuration: %v\n", err)
		return err
	}
	if progressbar != nil {
		progressbar.Add(4)
		_, _ = progressbar.Stop()
	}

	fmt.Println()
	pterm.DefaultBox.WithTitle("Setup Complete!").WithTitleTopCenter().Println(setupCompleteMessage(cfg.MailDomain, result.AdminPassword))
	return nil
}

// Prepare loads and migrates an existing configuration in workDir, or returns DefaultConfig if none exists.
// The boolean return value reports whether an existing configuration file was found.
func Prepare(workDir string) (*config.Config, bool, error) {
	if workDir == "" {
		workDir = "."
	}
	configPath := filepath.Join(workDir, config.ConfigFile)
	if _, err := os.Stat(configPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return config.DefaultConfig(), false, nil
		}
		return nil, false, err
	}

	existingCfg, err := config.LoadConfig(configPath)
	if err != nil {
		return nil, true, err
	}

	if err := existingCfg.Migrate(); err != nil {
		return nil, true, fmt.Errorf("migration failed: %w", err)
	}

	return existingCfg, true, nil
}

// Apply validates cfg and writes secrets/, docker-compose.yml, .darkpipe.yml, and .darkpipe-configured into opts.WorkDir.
func Apply(cfg *config.Config, opts ApplyOptions) (*ApplyResult, error) {
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("configuration validation failed: %w", err)
	}

	workDir := opts.WorkDir
	if workDir == "" {
		workDir = "."
	}
	if err := os.MkdirAll(workDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create work directory: %w", err)
	}

	secretsDir := filepath.Join(workDir, config.SecretsDir)
	composePath := filepath.Join(workDir, "docker-compose.yml")
	configPath := filepath.Join(workDir, config.ConfigFile)
	markerPath := filepath.Join(workDir, ".darkpipe-configured")

	if err := secrets.GenerateSecrets(secretsDir); err != nil {
		return nil, fmt.Errorf("failed to generate secrets: %w", err)
	}
	if err := compose.Generate(cfg, composePath); err != nil {
		return nil, fmt.Errorf("failed to generate compose file: %w", err)
	}
	if err := config.SaveConfig(cfg, configPath); err != nil {
		return nil, fmt.Errorf("failed to save config: %w", err)
	}
	if err := os.WriteFile(markerPath, []byte("configured"), 0644); err != nil {
		return nil, fmt.Errorf("failed to create marker file: %w", err)
	}

	adminPassword, err := secrets.ReadSecret(secretsDir, "admin_password.txt")
	if err != nil {
		pterm.Warning.Printf("Could not read generated admin password: %v\n", err)
	}

	return &ApplyResult{
		SecretsDir:    secretsDir,
		ComposePath:   composePath,
		ConfigPath:    configPath,
		MarkerPath:    markerPath,
		AdminPassword: adminPassword,
	}, nil
}

func isQuickSetupMode(setupMode string) bool {
	return setupMode == quickSetupMode
}

func (f *Flow) askRequiredQuestions(cfg *config.Config) error {
	if err := f.askMailDomain(cfg); err != nil {
		return err
	}
	if err := f.askRelayHostname(cfg); err != nil {
		return err
	}
	return f.askAdminEmail(cfg)
}

func (f *Flow) askAdvancedQuestions(cfg *config.Config) error {
	if err := f.askMailServer(cfg); err != nil {
		return err
	}
	if err := f.askWebmail(cfg); err != nil {
		return err
	}
	if err := f.askCalendar(cfg); err != nil {
		return err
	}
	if err := f.askTransport(cfg); err != nil {
		return err
	}
	if err := f.askQueueEnabled(cfg); err != nil {
		return err
	}
	return f.askStrictMode(cfg)
}

func setupCompleteMessage(mailDomain, adminPassword string) string {
	msg := "DarkPipe has been configured successfully.\n\n"
	if adminPassword != "" {
		msg += "Generated admin password (shown once — also saved in secrets/admin_password.txt):\n" +
			"  " + adminPassword + "\n\n"
	}
	msg += "Next steps:\n" +
		"  1. Review docker-compose.yml\n" +
		"  2. Set up DNS records: dns-setup --domain " + mailDomain + "\n" +
		"  3. Start services: docker compose up -d\n" +
		"  4. Check logs: docker compose logs -f"
	return msg
}

func (f *Flow) askMailDomain(cfg *config.Config) error {
	val, err := f.prompter.Input("Primary mail domain:", cfg.MailDomain, func(domain string) error {
		spinner, _ := pterm.DefaultSpinner.Start("Validating DNS for " + domain + "...")

		if err := f.checker.ValidateDomain(domain); err != nil {
			if spinner != nil {
				spinner.Fail("DNS validation warning: " + err.Error())
			}
			pterm.Warning.Println("You can continue setup, but make sure to configure DNS before starting services")
			return nil
		}

		if spinner != nil {
			spinner.Success("DNS validation passed")
		}
		return nil
	})
	if err != nil {
		return err
	}
	cfg.MailDomain = val
	return nil
}

func (f *Flow) askRelayHostname(cfg *config.Config) error {
	val, err := f.prompter.Input("Cloud relay hostname (must have port 25 open):", cfg.RelayHostname, func(hostname string) error {
		spinner, _ := pterm.DefaultSpinner.Start("Testing SMTP port 25 on " + hostname + "...")

		if err := f.checker.ValidateSMTPPort(hostname, 25); err != nil {
			if spinner != nil {
				spinner.Fail("Port 25 test warning: " + err.Error())
			}
			pterm.Warning.Println("Many VPS providers block port 25. Ensure your provider allows SMTP.")
			return nil
		}

		if spinner != nil {
			spinner.Success("Port 25 is accessible")
		}
		return nil
	})
	if err != nil {
		return err
	}
	cfg.RelayHostname = val
	return nil
}

func (f *Flow) askAdminEmail(cfg *config.Config) error {
	val, err := f.prompter.Input("Admin email address:", cfg.AdminEmail, nil)
	if err != nil {
		return err
	}
	cfg.AdminEmail = val
	return nil
}

func (f *Flow) askMailServer(cfg *config.Config) error {
	val, err := f.prompter.Select(
		"Mail server component:",
		[]string{"stalwart", "maddy", "postfix-dovecot"},
		cfg.MailServer,
		func(value string, index int) string {
			descriptions := map[string]string{
				"stalwart":        "Modern, all-in-one (Rust, IMAP4rev2/JMAP/CalDAV/CardDAV)",
				"maddy":           "Minimal, Go-based single binary",
				"postfix-dovecot": "Traditional, battle-tested MTA+IMAP",
			}
			return descriptions[value]
		},
	)
	if err != nil {
		return err
	}
	cfg.MailServer = val
	return nil
}

func (f *Flow) askWebmail(cfg *config.Config) error {
	val, err := f.prompter.Select(
		"Webmail component:",
		[]string{"none", "roundcube", "snappymail"},
		cfg.Webmail,
		func(value string, index int) string {
			descriptions := map[string]string{
				"none":       "No webmail (IMAP only)",
				"roundcube":  "Traditional, feature-rich, PHP-based",
				"snappymail": "Modern, fast, lightweight (recommended)",
			}
			return descriptions[value]
		},
	)
	if err != nil {
		return err
	}
	cfg.Webmail = val
	return nil
}

func (f *Flow) askCalendar(cfg *config.Config) error {
	options := calendarOptions(cfg)
	val, err := f.prompter.Select(
		"Calendar/Contacts component:",
		options,
		cfg.Calendar,
		func(value string, index int) string {
			descriptions := map[string]string{
				"none":     "No calendar/contacts",
				"radicale": "Standalone CalDAV/CardDAV server",
				"builtin":  "Stalwart built-in CalDAV/CardDAV",
			}
			return descriptions[value]
		},
	)
	if err != nil {
		return err
	}
	cfg.Calendar = val
	return nil
}

func calendarOptions(cfg *config.Config) []string {
	if cfg.MailServer == "stalwart" {
		return []string{"none", "radicale", "builtin"}
	}

	if cfg.Calendar == "builtin" {
		cfg.Calendar = "radicale"
	}
	return []string{"none", "radicale"}
}

func (f *Flow) askTransport(cfg *config.Config) error {
	val, err := f.prompter.Select(
		"Transport layer:",
		[]string{"wireguard", "mtls"},
		cfg.Transport,
		func(value string, index int) string {
			descriptions := map[string]string{
				"wireguard": "WireGuard VPN (recommended, simpler NAT traversal)",
				"mtls":      "Mutual TLS (for restrictive networks)",
			}
			return descriptions[value]
		},
	)
	if err != nil {
		return err
	}
	cfg.Transport = val
	return nil
}

func (f *Flow) askQueueEnabled(cfg *config.Config) error {
	val, err := f.prompter.Confirm("Enable message queuing (for offline relay)?", cfg.QueueEnabled)
	if err != nil {
		return err
	}
	cfg.QueueEnabled = val
	return nil
}

func (f *Flow) askStrictMode(cfg *config.Config) error {
	val, err := f.prompter.Confirm("Enable TLS strict mode?", cfg.StrictMode)
	if err != nil {
		return err
	}
	cfg.StrictMode = val
	return nil
}

func displaySummary(cfg *config.Config) {
	tableData := pterm.TableData{
		{"Setting", "Value"},
		{"Mail Domain", cfg.MailDomain},
		{"Relay Hostname", cfg.RelayHostname},
		{"Admin Email", cfg.AdminEmail},
		{"Mail Server", cfg.MailServer},
		{"Webmail", cfg.Webmail},
		{"Calendar/Contacts", cfg.Calendar},
		{"Transport", cfg.Transport},
		{"Queue Enabled", fmt.Sprintf("%v", cfg.QueueEnabled)},
		{"TLS Strict Mode", fmt.Sprintf("%v", cfg.StrictMode)},
	}

	_ = pterm.DefaultTable.WithHasHeader().WithData(tableData).Render()
}
