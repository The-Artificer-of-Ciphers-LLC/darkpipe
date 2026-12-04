// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package wizard

import (
	"context"
	"fmt"

	"github.com/darkpipe/darkpipe/deploy/setup/pkg/imapsync"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/mailmigrate"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/migrationdest"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/migrationsource"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/providers"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-webdav/caldav"
	"github.com/emersion/go-webdav/carddav"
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

func resolveSourcePrincipal(cfg *MigrationConfig) string {
	if cfg.SourceUser != "" {
		return cfg.SourceUser
	}
	return cfg.DestUser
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
func (f *Flow) connectToSource(ctx context.Context, cfg *MigrationConfig) (*imapclient.Client, *caldav.Client, *carddav.Client, error) {
	adapters, err := f.deps.Source.OpenAdapters(ctx, cfg.Provider)
	if err != nil {
		return nil, nil, nil, err
	}
	return adapters.IMAP, adapters.CalDAV, adapters.CardDAV, nil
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
func (f *Flow) connectToDestination(ctx context.Context, cfg *MigrationConfig) (*imapclient.Client, *caldav.Client, *carddav.Client, error) {
	adapters, err := f.deps.Dest.Connect(ctx, migrationdest.Config{
		DestIMAP:    cfg.DestIMAP,
		DestCalDAV:  cfg.DestCalDAV,
		DestCardDAV: cfg.DestCardDAV,
		DestUser:    cfg.DestUser,
		DestPass:    cfg.DestPass,
		TLSPolicy:   migrationdest.RequireTLS,
	})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("destination connection failed: %w", err)
	}
	for _, w := range adapters.Warnings {
		f.deps.UI.Warning(fmt.Sprintf("Destination adapter warning: %v", w))
	}
	return adapters.IMAP, adapters.CalDAV, adapters.CardDAV, nil
}

// DryRunResult holds aggregated dry-run results
type DryRunResult struct {
	TotalFolders   int
	TotalMessages  uint32
	TotalCalEvents int
	TotalContacts  int
}

// runDryRun executes dry-run for all data types
func (f *Flow) runDryRun(ctx context.Context, cfg *MigrationConfig, imapSync imapsync.Module, calSync *mailmigrate.CalDAVSync, cardSync *mailmigrate.CardDAVSync) (*DryRunResult, error) {
	ui := f.deps.UI
	result := &DryRunResult{}

	// IMAP dry-run
	ui.Info("Scanning IMAP folders...")
	imapDryRun, err := imapSync.Preview(ctx)
	if err != nil {
		return nil, fmt.Errorf("IMAP dry-run failed: %w", err)
	}

	// Display folder table
	folderData := [][]string{{"Folder", "Messages", "Mapped To", "Status"}}
	for _, folder := range imapDryRun.Folders {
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

	result.TotalFolders = len(imapDryRun.Folders)
	result.TotalMessages = imapDryRun.TotalMessages

	sourcePrincipal := resolveSourcePrincipal(cfg)

	// CalDAV dry-run if applicable
	if calSync != nil && calSync.Source != nil {
		ui.Info("Scanning calendars...")
		calDryRun, err := calSync.DryRun(ctx, sourcePrincipal)
		if err != nil {
			ui.Warning(fmt.Sprintf("CalDAV dry-run failed (skipping calendars): %v", err))
		} else {
			calData := [][]string{{"Calendar", "Events"}}
			for _, cal := range calDryRun.Calendars {
				calData = append(calData, []string{cal.Name, fmt.Sprintf("%d", cal.EventCount)})
				result.TotalCalEvents += cal.EventCount
			}
			ui.Table(calData)
		}
	}

	// CardDAV dry-run if applicable
	if cardSync != nil && cardSync.Source != nil {
		ui.Info("Scanning contacts...")
		cardDryRun, err := cardSync.DryRun(ctx, sourcePrincipal)
		if err != nil {
			ui.Warning(fmt.Sprintf("CardDAV dry-run failed (skipping contacts): %v", err))
		} else {
			cardData := [][]string{{"Address Book", "Contacts"}}
			for _, book := range cardDryRun.Books {
				cardData = append(cardData, []string{book.Name, fmt.Sprintf("%d", book.ContactCount)})
				result.TotalContacts += book.ContactCount
			}
			ui.Table(cardData)
		}
	}

	// VCF file dry-run if provided
	if cfg.VCFFile != "" {
		ui.Info(fmt.Sprintf("Scanning VCF file: %s", cfg.VCFFile))
		vcfDryRun, err := mailmigrate.DryRunVCF(cfg.VCFFile)
		if err != nil {
			ui.Warning(fmt.Sprintf("VCF dry-run failed: %v", err))
		} else {
			ui.Success(fmt.Sprintf("VCF file contains %d contacts", vcfDryRun.Total))
			result.TotalContacts += vcfDryRun.Total
		}
	}

	// ICS file dry-run if provided
	if cfg.ICSFile != "" {
		ui.Info(fmt.Sprintf("Scanning ICS file: %s", cfg.ICSFile))
		icsDryRun, err := mailmigrate.DryRunICS(cfg.ICSFile)
		if err != nil {
			ui.Warning(fmt.Sprintf("ICS dry-run failed: %v", err))
		} else {
			ui.Success(fmt.Sprintf("ICS file contains %d events", icsDryRun.Total))
			result.TotalCalEvents += icsDryRun.Total
		}
	}

	return result, nil
}

// MigrationResult holds aggregated migration results
type MigrationResult struct {
	MessagesMigrated int
	MessagesSkipped  int
	MessagesErrors   int
	CalEventsMigrated int
	CalEventsErrors  int
	ContactsCreated  int
	ContactsMerged   int
	ContactsErrors   int
}

// runMigration executes the actual migration with progress bars
func (f *Flow) runMigration(ctx context.Context, cfg *MigrationConfig, imapSync imapsync.Module, calSync *mailmigrate.CalDAVSync, cardSync *mailmigrate.CardDAVSync, totalFolders int) (*MigrationResult, error) {
	ui := f.deps.UI
	result := &MigrationResult{}

	// Create progress tracker
	progress := NewMigrationProgress()
	progress.Start()
	progress.SetOverall(totalFolders)

	// Wire up progress callbacks
	imapSync.SetProgressCallbacks(progress.UpdateFolder, progress.StartFolder, progress.CompleteFolder)

	// Run IMAP sync
	imapResult, err := imapSync.Execute(ctx)
	if err != nil {
		progress.Stop()
		return nil, fmt.Errorf("IMAP sync failed: %w", err)
	}

	result.MessagesMigrated = imapResult.TotalMigrated
	result.MessagesSkipped = imapResult.TotalSkipped
	result.MessagesErrors = imapResult.TotalErrors

	sourcePrincipal := resolveSourcePrincipal(cfg)

	// Run CalDAV sync if applicable
	if calSync != nil && calSync.Source != nil {
		ui.Info("Migrating calendars...")
		calResult, err := calSync.SyncAll(ctx, sourcePrincipal, cfg.DestUser)
		if err != nil {
			ui.Warning(fmt.Sprintf("CalDAV sync failed: %v", err))
		} else {
			result.CalEventsMigrated = calResult.Migrated
			result.CalEventsErrors = calResult.Errors
		}
	}

	// Run CardDAV sync if applicable
	if cardSync != nil && cardSync.Source != nil {
		ui.Info("Migrating contacts...")
		cardResult, err := cardSync.SyncAll(ctx, sourcePrincipal, cfg.DestUser)
		if err != nil {
			ui.Warning(fmt.Sprintf("CardDAV sync failed: %v", err))
		} else {
			result.ContactsCreated = cardResult.Created
			result.ContactsMerged = cardResult.Merged
			result.ContactsErrors = cardResult.Errors
		}
	}

	// Import VCF if provided
	if cfg.VCFFile != "" {
		ui.Info(fmt.Sprintf("Importing VCF file: %s", cfg.VCFFile))
		// Note: This requires a CardDAV client, skip if not available
		if cardSync != nil && cardSync.Dest != nil {
			vcfResult, err := mailmigrate.ImportVCF(ctx, cfg.VCFFile, cardSync.Dest, "/default/", cardSync.State, cfg.StatePath, cfg.ContactsMode, nil)
			if err != nil {
				ui.Warning(fmt.Sprintf("VCF import failed: %v", err))
			} else {
				result.ContactsCreated += vcfResult.Created
				result.ContactsMerged += vcfResult.Merged
				result.ContactsErrors += vcfResult.Errors
			}
		}
	}

	// Import ICS if provided
	if cfg.ICSFile != "" {
		ui.Info(fmt.Sprintf("Importing ICS file: %s", cfg.ICSFile))
		// Note: This requires a CalDAV client, skip if not available
		if calSync != nil && calSync.Dest != nil {
			icsResult, err := mailmigrate.ImportICS(ctx, cfg.ICSFile, calSync.Dest, "/default/", calSync.State, cfg.StatePath, nil)
			if err != nil {
				ui.Warning(fmt.Sprintf("ICS import failed: %v", err))
			} else {
				result.CalEventsMigrated += icsResult.Imported
				result.CalEventsErrors += icsResult.Errors
			}
		}
	}

	progress.Stop()

	return result, nil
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

