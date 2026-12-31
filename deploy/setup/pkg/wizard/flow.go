// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package wizard

import (
	"context"
	"fmt"

	"github.com/AlecAivazis/survey/v2"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/migrationdest"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/migrationsource"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/migrationsync"
	"github.com/pterm/pterm"
)

// FlowUI abstracts terminal output and interactive prompts for the migration wizard.
type FlowUI interface {
	Header(title string)
	Section(title string)
	Info(msg string)
	Warning(msg string)
	Success(msg string)
	Box(title, body string)
	Table(rows [][]string)
	Line(msg string)
	AskInput(message string, secret bool) (string, error)
	Confirm(message string, defaultVal bool) (bool, error)
}

type ptermSurveyUI struct{}

func (ptermSurveyUI) Header(title string) {
	pterm.DefaultHeader.WithFullWidth().Println(title)
	fmt.Println()
}

func (ptermSurveyUI) Section(title string) { pterm.DefaultSection.Println(title) }
func (ptermSurveyUI) Info(msg string)    { pterm.Info.Println(msg) }
func (ptermSurveyUI) Warning(msg string) { pterm.Warning.Println(msg) }
func (ptermSurveyUI) Success(msg string) { pterm.Success.Println(msg) }

func (ptermSurveyUI) Box(title, body string) {
	pterm.DefaultBox.WithTitle(title).WithTitleTopCenter().Println(body)
	fmt.Println()
}

func (ptermSurveyUI) Table(rows [][]string) {
	_ = pterm.DefaultTable.WithHasHeader().WithData(rows).Render()
	fmt.Println()
}

func (ptermSurveyUI) Line(msg string) { fmt.Println(msg) }

func (ptermSurveyUI) AskInput(message string, secret bool) (string, error) {
	var val string
	if secret {
		if err := survey.AskOne(&survey.Password{Message: message}, &val, survey.WithValidator(survey.Required)); err != nil {
			return "", err
		}
		return val, nil
	}
	if err := survey.AskOne(&survey.Input{Message: message}, &val, survey.WithValidator(survey.Required)); err != nil {
		return "", err
	}
	return val, nil
}

func (ptermSurveyUI) Confirm(message string, defaultVal bool) (bool, error) {
	proceed := defaultVal
	if err := survey.AskOne(&survey.Confirm{Message: message, Default: defaultVal}, &proceed); err != nil {
		return false, err
	}
	return proceed, nil
}

// FlowDeps holds injectable dependencies for the migration wizard flow.
type FlowDeps struct {
	Source      migrationsource.Module
	Dest        migrationdest.Module
	NewSync     func(cfg migrationsync.Config) (migrationsync.Module, error)
	NewProgress func() migrationsync.ProgressReporter
	UI          FlowUI
}

// DefaultDeps returns the default production dependencies for Flow.
func DefaultDeps() FlowDeps {
	return FlowDeps{
		Source:      migrationsource.New(),
		Dest:        migrationdest.New(),
		NewSync:     migrationsync.New,
		NewProgress: func() migrationsync.ProgressReporter { return NewMigrationProgress() },
		UI:          ptermSurveyUI{},
	}
}

// Flow orchestrates migration wizard phases behind one seam.
type Flow struct {
	deps FlowDeps
}

// NewFlow creates a Flow with the given dependencies, falling back to defaults for nil fields.
func NewFlow(deps FlowDeps) *Flow {
	defaults := DefaultDeps()
	if deps.Source == nil {
		deps.Source = defaults.Source
	}
	if deps.Dest == nil {
		deps.Dest = defaults.Dest
	}
	if deps.NewSync == nil {
		deps.NewSync = defaults.NewSync
	}
	if deps.NewProgress == nil {
		deps.NewProgress = defaults.NewProgress
	}
	if deps.UI == nil {
		deps.UI = defaults.UI
	}
	return &Flow{deps: deps}
}

func (f *Flow) Run(ctx context.Context, cfg *MigrationConfig) error {
	ui := f.deps.UI
	ui.Header(fmt.Sprintf("Mail Migration - %s", cfg.Provider.Name()))

	ui.Section("Provider Authentication")
	if err := f.runProviderPrompts(ctx, cfg); err != nil {
		return fmt.Errorf("provider authentication failed: %w", err)
	}
	if cfg.SourceUser == "" {
		cfg.SourceUser = cfg.Provider.SourceUser()
	}
	if err := f.showSourceMetadata(ctx, cfg); err != nil {
		ui.Warning(fmt.Sprintf("Could not load source metadata preview: %v", err))
	}

	ui.Info("Connecting to source provider...")
	srcAdapters, err := f.connectToSource(ctx, cfg)
	if err != nil {
		return fmt.Errorf("source connection failed: %w", err)
	}
	defer func() {
		if srcAdapters.IMAP != nil {
			srcAdapters.IMAP.Close()
		}
	}()

	if err := f.promptDestinationCredentials(cfg); err != nil {
		return fmt.Errorf("destination credentials failed: %w", err)
	}

	ui.Info("Connecting to destination DarkPipe server...")
	destAdapters, err := f.connectToDestination(ctx, cfg)
	if err != nil {
		return fmt.Errorf("destination connection failed: %w", err)
	}
	defer func() {
		if destAdapters.IMAP != nil {
			destAdapters.IMAP.Close()
		}
	}()

	labelsAsKeywords := cfg.Provider != nil && cfg.Provider.SupportsLabels() && !cfg.LabelsAsFolders
	syncMod, err := f.deps.NewSync(migrationsync.Config{
		Provider:         cfg.Provider,
		FolderMap:        cfg.FolderMap,
		LabelsAsFolders:  cfg.LabelsAsFolders,
		LabelsAsKeywords: labelsAsKeywords,
		StatePath:        cfg.StatePath,
		ContactsMode:     cfg.ContactsMode,
		BatchSize:        cfg.BatchSize,
		SourceUser:       cfg.SourceUser,
		DestUser:         cfg.DestUser,
		VCFFile:          cfg.VCFFile,
		ICSFile:          cfg.ICSFile,
		SourceIMAP:       srcAdapters.IMAP,
		DestIMAP:         destAdapters.IMAP,
		SourceCalDAV:     srcAdapters.CalDAV,
		DestCalDAV:       destAdapters.CalDAV,
		SourceCardDAV:    srcAdapters.CardDAV,
		DestCardDAV:      destAdapters.CardDAV,
		Progress:         f.deps.NewProgress(),
	})
	if err != nil {
		return fmt.Errorf("failed to initialize migration sync: %w", err)
	}

	ui.Line("")
	ui.Section("Migration Preview (Dry-Run)")
	dryRunResult, err := f.runDryRun(ctx, syncMod)
	if err != nil {
		return fmt.Errorf("dry-run failed: %w", err)
	}

	ui.Line("")
	ui.Box("Migration Summary", fmt.Sprintf("Total: %d messages in %d folders\n       %d calendar events\n       %d contacts", dryRunResult.TotalMessages, dryRunResult.TotalFolders, dryRunResult.TotalCalEvents, dryRunResult.TotalContacts))

	if !cfg.Apply {
		ui.Info("This was a dry-run preview. No data was migrated.")
		ui.Info("Run with --apply to execute the migration.")
		return nil
	}

	return f.runApplyPhase(ctx, cfg, syncMod, dryRunResult)
}

func (f *Flow) runApplyPhase(ctx context.Context, cfg *MigrationConfig, syncMod migrationsync.Module, dryRunResult *DryRunResult) error {
	ui := f.deps.UI
	proceed, err := ui.Confirm(fmt.Sprintf("Migrate %d messages, %d events, %d contacts?", dryRunResult.TotalMessages, dryRunResult.TotalCalEvents, dryRunResult.TotalContacts), false)
	if err != nil || !proceed {
		ui.Warning("Migration cancelled by user")
		return nil
	}
	ui.Line("")
	ui.Section("Executing Migration")
	migrationResult, err := f.runMigration(ctx, syncMod)
	if err != nil {
		return fmt.Errorf("migration failed: %w", err)
	}
	ui.Line("")
	ui.Section("Migration Complete")
	f.displayMigrationSummary(migrationResult, cfg.StatePath)
	return nil
}
