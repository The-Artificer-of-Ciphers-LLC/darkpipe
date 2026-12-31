// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package migrationsync

import (
	"context"
	"fmt"

	"github.com/darkpipe/darkpipe/deploy/setup/pkg/mailmigrate"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/providers"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-webdav/caldav"
	"github.com/emersion/go-webdav/carddav"
)

// ProgressReporter receives migration progress updates for folders and items.
type ProgressReporter interface {
	Start() error
	SetOverall(total int)
	StartFolder(name string, total int)
	UpdateFolder(name string, current, total int)
	CompleteFolder(name string)
	Stop()
}

type noopProgress struct{}

func (noopProgress) Start() error                       { return nil }
func (noopProgress) SetOverall(int)                     {}
func (noopProgress) StartFolder(string, int)            {}
func (noopProgress) UpdateFolder(string, int, int)      {}
func (noopProgress) CompleteFolder(string)              {}
func (noopProgress) Stop()                              {}

// Config configures a multi-protocol migration sync session.
type Config struct {
	Provider         providers.Provider
	FolderMap        map[string]string
	LabelsAsFolders  bool
	LabelsAsKeywords bool
	StatePath        string
	ContactsMode     string
	BatchSize        int
	SourceUser       string
	DestUser         string
	VCFFile          string
	ICSFile          string

	SourceIMAP    *imapclient.Client
	DestIMAP      *imapclient.Client
	SourceCalDAV  *caldav.Client
	DestCalDAV    *caldav.Client
	SourceCardDAV *carddav.Client
	DestCardDAV   *carddav.Client

	Progress ProgressReporter
}

// FolderPreview describes a source IMAP folder in a dry-run preview.
type FolderPreview struct {
	Name     string
	Messages uint32
	MappedTo string
	Skipped  bool
}

// CalendarPreview describes a source calendar in a dry-run preview.
type CalendarPreview struct {
	Name       string
	EventCount int
}

// AddressBookPreview describes a source address book in a dry-run preview.
type AddressBookPreview struct {
	Name         string
	ContactCount int
}

// PreviewResult holds aggregated dry-run preview data across all protocols.
type PreviewResult struct {
	Folders        []FolderPreview
	TotalFolders   int
	TotalMessages  uint32
	Calendars      []CalendarPreview
	AddressBooks   []AddressBookPreview
	VCFContacts    int
	ICSEvents      int
	TotalCalEvents int
	TotalContacts  int
	Warnings       []string
}

// FolderResult holds the execution result for a single IMAP folder.
type FolderResult struct {
	Folder   string
	Migrated int
	Skipped  int
	Errors   int
}

// ExecuteResult holds aggregated migration results across all protocols.
type ExecuteResult struct {
	Folders           []FolderResult
	MessagesMigrated  int
	MessagesSkipped   int
	MessagesErrors    int
	CalEventsMigrated int
	CalEventsSkipped  int
	CalEventsErrors   int
	ContactsCreated   int
	ContactsMerged    int
	ContactsSkipped   int
	ContactsErrors    int
	Warnings          []string
}

// Module defines the unified multi-protocol migration sync seam.
type Module interface {
	Preview(ctx context.Context) (*PreviewResult, error)
	Execute(ctx context.Context) (*ExecuteResult, error)
}

type engine struct {
	cfg          Config
	state        *mailmigrate.MigrationState
	mapper       *mailmigrate.FolderMapper
	imapSync     *mailmigrate.IMAPSync
	calSync      *mailmigrate.CalDAVSync
	cardSync     *mailmigrate.CardDAVSync
	progress     ProgressReporter
	totalFolders int
}

// New constructs a multi-protocol migration sync Module with resumable state checkpointing.
func New(cfg Config) (Module, error) {
	state, err := loadState(cfg.StatePath)
	if err != nil {
		return nil, fmt.Errorf("failed to load migration state: %w", err)
	}

	mapper := mailmigrate.NewFolderMapperFromProvider(cfg.Provider, cfg.FolderMap)
	mapper.LabelsAsFolders = cfg.LabelsAsFolders

	imapSync := mailmigrate.NewIMAPSync(cfg.SourceIMAP, cfg.DestIMAP, state, mapper, cfg.StatePath)
	if cfg.BatchSize > 0 {
		imapSync.BatchSize = cfg.BatchSize
	}
	if !cfg.LabelsAsFolders {
		imapSync.LabelsAsKeywords = cfg.LabelsAsKeywords
	}

	var calSync *mailmigrate.CalDAVSync
	if cfg.SourceCalDAV != nil || cfg.DestCalDAV != nil {
		calSync = mailmigrate.NewCalDAVSync(cfg.SourceCalDAV, cfg.DestCalDAV, state, cfg.StatePath)
	}

	var cardSync *mailmigrate.CardDAVSync
	if cfg.SourceCardDAV != nil || cfg.DestCardDAV != nil {
		cardSync = mailmigrate.NewCardDAVSync(cfg.SourceCardDAV, cfg.DestCardDAV, state, cfg.StatePath)
		if cfg.ContactsMode != "" {
			cardSync.MergeMode = cfg.ContactsMode
		}
	}

	progress := cfg.Progress
	if progress == nil {
		progress = noopProgress{}
	}

	return &engine{
		cfg:      cfg,
		state:    state,
		mapper:   mapper,
		imapSync: imapSync,
		calSync:  calSync,
		cardSync: cardSync,
		progress: progress,
	}, nil
}

func loadState(statePath string) (*mailmigrate.MigrationState, error) {
	if statePath == "" {
		return &mailmigrate.MigrationState{
			CalEvents: make(map[string]bool),
			Contacts:  make(map[string]bool),
			Messages:  make(map[string]bool),
			Folders:   make(map[string]bool),
		}, nil
	}
	return mailmigrate.NewMigrationState(statePath)
}

func resolveSourcePrincipal(cfg Config) string {
	if cfg.SourceUser != "" {
		return cfg.SourceUser
	}
	return cfg.DestUser
}

// Preview scans all configured protocols and files without mutating destination state.
func (e *engine) Preview(ctx context.Context) (*PreviewResult, error) {
	res := &PreviewResult{}

	if e.cfg.SourceIMAP != nil {
		dr, err := e.imapSync.DryRun(ctx)
		if err != nil {
			return nil, fmt.Errorf("IMAP dry-run failed: %w", err)
		}
		res.Folders = make([]FolderPreview, 0, len(dr.Folders))
		for _, f := range dr.Folders {
			res.Folders = append(res.Folders, FolderPreview{
				Name:     f.Name,
				Messages: f.Messages,
				MappedTo: f.MappedTo,
				Skipped:  f.WillSkip,
			})
		}
		res.TotalFolders = len(dr.Folders)
		res.TotalMessages = dr.TotalMessages
		e.totalFolders = res.TotalFolders
	}

	sourcePrincipal := resolveSourcePrincipal(e.cfg)

	if e.calSync != nil && e.cfg.SourceCalDAV != nil {
		calDryRun, err := e.calSync.DryRun(ctx, sourcePrincipal)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("CalDAV dry-run failed (skipping calendars): %v", err))
		} else {
			for _, cal := range calDryRun.Calendars {
				res.Calendars = append(res.Calendars, CalendarPreview{
					Name:       cal.Name,
					EventCount: cal.EventCount,
				})
				res.TotalCalEvents += cal.EventCount
			}
		}
	}

	if e.cardSync != nil && e.cfg.SourceCardDAV != nil {
		cardDryRun, err := e.cardSync.DryRun(ctx, sourcePrincipal)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("CardDAV dry-run failed (skipping contacts): %v", err))
		} else {
			for _, book := range cardDryRun.Books {
				res.AddressBooks = append(res.AddressBooks, AddressBookPreview{
					Name:         book.Name,
					ContactCount: book.ContactCount,
				})
				res.TotalContacts += book.ContactCount
			}
		}
	}

	if e.cfg.VCFFile != "" {
		vcfDryRun, err := mailmigrate.DryRunVCF(e.cfg.VCFFile)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("VCF dry-run failed: %v", err))
		} else {
			res.VCFContacts = vcfDryRun.Total
			res.TotalContacts += vcfDryRun.Total
		}
	}

	if e.cfg.ICSFile != "" {
		icsDryRun, err := mailmigrate.DryRunICS(e.cfg.ICSFile)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("ICS dry-run failed: %v", err))
		} else {
			res.ICSEvents = icsDryRun.Total
			res.TotalCalEvents += icsDryRun.Total
		}
	}

	return res, nil
}

// Execute runs the migration across all configured protocols and files.
func (e *engine) Execute(ctx context.Context) (*ExecuteResult, error) {
	res := &ExecuteResult{}

	_ = e.progress.Start()
	defer e.progress.Stop()

	if e.cfg.SourceIMAP != nil && e.cfg.DestIMAP != nil {
		totalFolders := e.totalFolders
		if totalFolders == 0 {
			if folders, err := e.imapSync.ListSourceFolders(ctx); err == nil {
				totalFolders = len(folders)
			}
		}
		e.progress.SetOverall(totalFolders)
		e.imapSync.OnProgress = e.progress.UpdateFolder
		e.imapSync.OnFolderStart = e.progress.StartFolder
		e.imapSync.OnFolderDone = e.progress.CompleteFolder

		imapResult, err := e.imapSync.SyncAll(ctx)
		if err != nil {
			return nil, fmt.Errorf("IMAP sync failed: %w", err)
		}
		res.Folders = make([]FolderResult, 0, len(imapResult.Folders))
		for _, f := range imapResult.Folders {
			res.Folders = append(res.Folders, FolderResult{
				Folder:   f.Folder,
				Migrated: f.Migrated,
				Skipped:  f.Skipped,
				Errors:   f.Errors,
			})
		}
		res.MessagesMigrated = imapResult.TotalMigrated
		res.MessagesSkipped = imapResult.TotalSkipped
		res.MessagesErrors = imapResult.TotalErrors
	}

	sourcePrincipal := resolveSourcePrincipal(e.cfg)

	if e.calSync != nil && e.cfg.SourceCalDAV != nil && e.cfg.DestCalDAV != nil {
		calResult, err := e.calSync.SyncAll(ctx, sourcePrincipal, e.cfg.DestUser)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("CalDAV sync failed: %v", err))
		} else {
			res.CalEventsMigrated += calResult.Migrated
			res.CalEventsSkipped += calResult.Skipped
			res.CalEventsErrors += calResult.Errors
		}
	}

	if e.cardSync != nil && e.cfg.SourceCardDAV != nil && e.cfg.DestCardDAV != nil {
		cardResult, err := e.cardSync.SyncAll(ctx, sourcePrincipal, e.cfg.DestUser)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("CardDAV sync failed: %v", err))
		} else {
			res.ContactsCreated += cardResult.Created
			res.ContactsMerged += cardResult.Merged
			res.ContactsSkipped += cardResult.Skipped
			res.ContactsErrors += cardResult.Errors
		}
	}

	if e.cfg.VCFFile != "" && e.cfg.DestCardDAV != nil {
		vcfResult, err := mailmigrate.ImportVCF(ctx, e.cfg.VCFFile, e.cfg.DestCardDAV, "/default/", e.state, e.cfg.StatePath, e.cfg.ContactsMode, nil)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("VCF import failed: %v", err))
		} else {
			res.ContactsCreated += vcfResult.Created
			res.ContactsMerged += vcfResult.Merged
			res.ContactsSkipped += vcfResult.Skipped
			res.ContactsErrors += vcfResult.Errors
		}
	}

	if e.cfg.ICSFile != "" && e.cfg.DestCalDAV != nil {
		icsResult, err := mailmigrate.ImportICS(ctx, e.cfg.ICSFile, e.cfg.DestCalDAV, "/default/", e.state, e.cfg.StatePath, nil)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("ICS import failed: %v", err))
		} else {
			res.CalEventsMigrated += icsResult.Imported
			res.CalEventsSkipped += icsResult.Skipped
			res.CalEventsErrors += icsResult.Errors
		}
	}

	return res, nil
}
