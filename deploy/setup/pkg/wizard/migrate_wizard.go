// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package wizard

import (
	"context"
	"fmt"

	"github.com/darkpipe/darkpipe/deploy/setup/pkg/migrationdest"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/migrationsource"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/migrationsync"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/providers"
)

// MigrationConfig holds all configuration for migration wizard
type MigrationConfig struct {
	Provider        providers.Provider
	Apply           bool
	FolderMap       map[string]string
	LabelsAsFolders bool
	StatePath       string
	ContactsMode    string
	DestIMAP        string
	DestCalDAV      string
	DestCardDAV     string
	SourceUser      string
	DestUser        string
	DestPass        string
	VCFFile         string
	ICSFile         string
	BatchSize       int
}

// RunMigrationWizard executes the interactive migration wizard
func RunMigrationWizard(ctx context.Context, cfg *MigrationConfig) error {
	return NewFlow(DefaultDeps()).Run(ctx, cfg)
}

// runProviderPrompts executes provider-specific authentication prompts
func (f *Flow) runProviderPrompts(ctx context.Context, cfg *MigrationConfig) error {
	return f.deps.Source.Authenticate(ctx, cfg.Provider)
}

func (f *Flow) showSourceMetadata(ctx context.Context, cfg *MigrationConfig) error {
	meta, err := f.deps.Source.DiscoverMetadata(ctx, cfg.Provider)
	if err != nil {
		return err
	}

	ui := f.deps.UI
	ui.Section("Source Metadata")
	ui.Line(fmt.Sprintf("Provider: %s (%s)", meta.ProviderName, meta.ProviderSlug))

	endpointRows := [][]string{{"Endpoint", "Value"}}
	for _, k := range []string{"imap", "caldav", "carddav"} {
		v := meta.Endpoints[k]
		if v == "" {
			v = "-"
		}
		endpointRows = append(endpointRows, []string{k, v})
	}
	ui.Table(endpointRows)

	capRows := [][]string{{"Capability", "Supported"}}
	for _, c := range []migrationsource.Capability{
		migrationsource.CapabilityLabels,
		migrationsource.CapabilityCalDAV,
		migrationsource.CapabilityCardDAV,
		migrationsource.CapabilityAPI,
	} {
		capRows = append(capRows, []string{string(c), fmt.Sprintf("%t", meta.Capabilities[c])})
	}
	ui.Table(capRows)

	if len(meta.Counts) > 0 {
		countRows := [][]string{{"Metric", "Count"}}
		for k, v := range meta.Counts {
			countRows = append(countRows, []string{k, fmt.Sprintf("%d", v)})
		}
		ui.Table(countRows)
	}
	return nil
}

// connectToSource connects to source IMAP/CalDAV/CardDAV
func (f *Flow) connectToSource(ctx context.Context, cfg *MigrationConfig) (*migrationsource.SourceAdapters, error) {
	return f.deps.Source.OpenAdapters(ctx, cfg.Provider)
}

// promptDestinationCredentials prompts for destination credentials if not provided
func (f *Flow) promptDestinationCredentials(cfg *MigrationConfig) error {
	ui := f.deps.UI
	if cfg.DestUser == "" {
		user, err := ui.AskInput("Destination mailbox username (email address):", false)
		if err != nil {
			return err
		}
		cfg.DestUser = user
	}

	if cfg.DestPass == "" {
		pass, err := ui.AskInput("Destination mailbox password:", true)
		if err != nil {
			return err
		}
		cfg.DestPass = pass
	}

	// Set defaults for destination endpoints if not provided
	if cfg.DestIMAP == "" {
		cfg.DestIMAP = "localhost:993" // Default DarkPipe IMAP
	}
	if cfg.DestCalDAV == "" {
		cfg.DestCalDAV = "http://localhost:5232" // Default Radicale
	}
	if cfg.DestCardDAV == "" {
		cfg.DestCardDAV = "http://localhost:5232" // Default Radicale
	}

	return nil
}

// connectToDestination connects to destination DarkPipe server
func (f *Flow) connectToDestination(ctx context.Context, cfg *MigrationConfig) (*migrationdest.DestinationAdapters, error) {
	adapters, err := f.deps.Dest.Connect(ctx, migrationdest.Config{
		DestIMAP:    cfg.DestIMAP,
		DestCalDAV:  cfg.DestCalDAV,
		DestCardDAV: cfg.DestCardDAV,
		DestUser:    cfg.DestUser,
		DestPass:    cfg.DestPass,
		TLSPolicy:   migrationdest.RequireTLS,
	})
	if err != nil {
		return nil, fmt.Errorf("destination connection failed: %w", err)
	}
	for _, w := range adapters.Warnings {
		f.deps.UI.Warning(fmt.Sprintf("Destination adapter warning: %v", w))
	}
	return adapters, nil
}

// DryRunResult holds aggregated dry-run results
type DryRunResult struct {
	TotalFolders   int
	TotalMessages  uint32
	TotalCalEvents int
	TotalContacts  int
}

// runDryRun executes dry-run for all data types via migrationsync.
func (f *Flow) runDryRun(ctx context.Context, syncMod migrationsync.Module) (*DryRunResult, error) {
	ui := f.deps.UI
	ui.Info("Scanning migration sources...")

	preview, err := syncMod.Preview(ctx)
	if err != nil {
		return nil, err
	}

	for _, w := range preview.Warnings {
		ui.Warning(w)
	}

	if len(preview.Folders) > 0 {
		folderData := [][]string{{"Folder", "Messages", "Mapped To", "Status"}}
		for _, folder := range preview.Folders {
			status := "migrate"
			if folder.Skipped {
				status = "skip"
			}
			folderData = append(folderData, []string{
				folder.Name,
				fmt.Sprintf("%d", folder.Messages),
				folder.MappedTo,
				status,
			})
		}
		ui.Table(folderData)
	}

	if len(preview.Calendars) > 0 {
		calData := [][]string{{"Calendar", "Events"}}
		for _, cal := range preview.Calendars {
			calData = append(calData, []string{cal.Name, fmt.Sprintf("%d", cal.EventCount)})
		}
		ui.Table(calData)
	}

	if len(preview.AddressBooks) > 0 {
		cardData := [][]string{{"Address Book", "Contacts"}}
		for _, book := range preview.AddressBooks {
			cardData = append(cardData, []string{book.Name, fmt.Sprintf("%d", book.ContactCount)})
		}
		ui.Table(cardData)
	}

	if preview.VCFContacts > 0 {
		ui.Success(fmt.Sprintf("VCF file contains %d contacts", preview.VCFContacts))
	}
	if preview.ICSEvents > 0 {
		ui.Success(fmt.Sprintf("ICS file contains %d events", preview.ICSEvents))
	}

	return &DryRunResult{
		TotalFolders:   preview.TotalFolders,
		TotalMessages:  preview.TotalMessages,
		TotalCalEvents: preview.TotalCalEvents,
		TotalContacts:  preview.TotalContacts,
	}, nil
}

// MigrationResult holds aggregated migration results
type MigrationResult struct {
	MessagesMigrated  int
	MessagesSkipped   int
	MessagesErrors    int
	CalEventsMigrated int
	CalEventsErrors   int
	ContactsCreated   int
	ContactsMerged    int
	ContactsErrors    int
}

// runMigration executes the actual migration via migrationsync.
func (f *Flow) runMigration(ctx context.Context, syncMod migrationsync.Module) (*MigrationResult, error) {
	ui := f.deps.UI
	execRes, err := syncMod.Execute(ctx)
	if err != nil {
		return nil, err
	}

	for _, w := range execRes.Warnings {
		ui.Warning(w)
	}

	return &MigrationResult{
		MessagesMigrated:  execRes.MessagesMigrated,
		MessagesSkipped:   execRes.MessagesSkipped,
		MessagesErrors:    execRes.MessagesErrors,
		CalEventsMigrated: execRes.CalEventsMigrated,
		CalEventsErrors:   execRes.CalEventsErrors,
		ContactsCreated:   execRes.ContactsCreated,
		ContactsMerged:    execRes.ContactsMerged,
		ContactsErrors:    execRes.ContactsErrors,
	}, nil
}

// displayMigrationSummary displays the final migration summary
func (f *Flow) displayMigrationSummary(result *MigrationResult, statePath string) {
	ui := f.deps.UI
	// Summary table
	summaryData := [][]string{
		{"Data Type", "Migrated", "Skipped/Merged", "Errors"},
		{
			"Messages",
			fmt.Sprintf("%d", result.MessagesMigrated),
			fmt.Sprintf("%d", result.MessagesSkipped),
			fmt.Sprintf("%d", result.MessagesErrors),
		},
		{
			"Calendar Events",
			fmt.Sprintf("%d", result.CalEventsMigrated),
			"-",
			fmt.Sprintf("%d", result.CalEventsErrors),
		},
		{
			"Contacts",
			fmt.Sprintf("%d (created)", result.ContactsCreated),
			fmt.Sprintf("%d (merged)", result.ContactsMerged),
			fmt.Sprintf("%d", result.ContactsErrors),
		},
	}

	ui.Table(summaryData)

	// State file info
	ui.Info(fmt.Sprintf("Migration state saved to: %s", statePath))
	ui.Info("You can resume an interrupted migration by running the same command again.")

	// Success message
	if result.MessagesErrors == 0 && result.CalEventsErrors == 0 && result.ContactsErrors == 0 {
		ui.Success("Migration completed successfully!")
	} else {
		ui.Warning("Migration completed with some errors (see details above)")
	}
}

