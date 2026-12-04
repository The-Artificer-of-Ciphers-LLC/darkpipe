// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package wizard

import (
	"context"
	"fmt"

	"github.com/AlecAivazis/survey/v2"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/imapsync"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/mailmigrate"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/migrationdest"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/migrationsource"
	"github.com/emersion/go-imap/v2/imapclient"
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
	NewIMAPSync func(source, dest *imapclient.Client, state *mailmigrate.MigrationState, mapper *mailmigrate.FolderMapper, statePath string) imapsync.Module
	UI          FlowUI
}

// DefaultDeps returns the default production dependencies for Flow.
func DefaultDeps() FlowDeps {
	return FlowDeps{
		Source:      migrationsource.New(),
		Dest:        migrationdest.New(),
		NewIMAPSync: imapsync.New,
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
	if deps.NewIMAPSync == nil {
		deps.NewIMAPSync = defaults.NewIMAPSync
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
	sourceIMAP, sourceCalDAV, sourceCardDAV, err := f.connectToSource(ctx, cfg)
	if err != nil {
		return fmt.Errorf("source connection failed: %w", err)
	}
	defer func() {
		if sourceIMAP != nil {
			sourceIMAP.Close()
		}
	}()

	if err := f.promptDestinationCredentials(cfg); err != nil {
		return fmt.Errorf("destination credentials failed: %w", err)
	}

	ui.Info("Connecting to destination DarkPipe server...")
	destIMAP, destCalDAV, destCardDAV, err := f.connectToDestination(ctx, cfg)
	if err != nil {
		return fmt.Errorf("destination connection failed: %w", err)
	}
	defer func() {
		if destIMAP != nil {
			destIMAP.Close()
		}
	}()

	state, err := mailmigrate.NewMigrationState(cfg.StatePath)
	if err != nil {
		return fmt.Errorf("failed to load migration state: %w", err)
	}

	folderMapper := mailmigrate.NewFolderMapperFromProvider(cfg.Provider, cfg.FolderMap)
	folderMapper.LabelsAsFolders = cfg.LabelsAsFolders
	imapSync := f.deps.NewIMAPSync(sourceIMAP, destIMAP, state, folderMapper, cfg.StatePath)
	imapSync.SetBatchSize(cfg.BatchSize)

	var calSync *mailmigrate.CalDAVSync
	if destCalDAV != nil && (sourceCalDAV != nil || cfg.ICSFile != "") {
		calSync = mailmigrate.NewCalDAVSync(sourceCalDAV, destCalDAV, state, cfg.StatePath)
	}
	var cardSync *mailmigrate.CardDAVSync
	if destCardDAV != nil && (sourceCardDAV != nil || cfg.VCFFile != "") {
		cardSync = mailmigrate.NewCardDAVSync(sourceCardDAV, destCardDAV, state, cfg.StatePath)
		cardSync.MergeMode = cfg.ContactsMode
	}

	ui.Line("")
	ui.Section("Migration Preview (Dry-Run)")
	dryRunResult, err := f.runDryRun(ctx, cfg, imapSync, calSync, cardSync)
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

	return f.runApplyPhase(ctx, cfg, imapSync, calSync, cardSync, dryRunResult)
}

func (f *Flow) runApplyPhase(ctx context.Context, cfg *MigrationConfig, imapSync imapsync.Module, calSync *mailmigrate.CalDAVSync, cardSync *mailmigrate.CardDAVSync, dryRunResult *DryRunResult) error {
	ui := f.deps.UI
	proceed, err := ui.Confirm(fmt.Sprintf("Migrate %d messages, %d events, %d contacts?", dryRunResult.TotalMessages, dryRunResult.TotalCalEvents, dryRunResult.TotalContacts), false)
	if err != nil || !proceed {
		ui.Warning("Migration cancelled by user")
		return nil
	}
	ui.Line("")
	ui.Section("Executing Migration")
	migrationResult, err := f.runMigration(ctx, cfg, imapSync, calSync, cardSync, dryRunResult.TotalFolders)
	if err != nil {
		return fmt.Errorf("migration failed: %w", err)
	}
	ui.Line("")
	ui.Section("Migration Complete")
	f.displayMigrationSummary(migrationResult, cfg.StatePath)
	return nil
}
