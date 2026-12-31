// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 The Artificer of Ciphers, LLC

package wizard

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/darkpipe/darkpipe/deploy/setup/pkg/migrationdest"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/migrationsource"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/migrationsync"
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/providers"
)

type stubSourceModule struct {
	authErr    error
	openErr    error
	metaErr    error
	authCalled bool
	openCalled bool
	metaCalled bool
	adapters   *migrationsource.SourceAdapters
	metadata   *migrationsource.SourceMetadata
}

func (s *stubSourceModule) Authenticate(_ context.Context, _ providers.Provider) error {
	s.authCalled = true
	return s.authErr
}

func (s *stubSourceModule) OpenAdapters(_ context.Context, _ providers.Provider) (*migrationsource.SourceAdapters, error) {
	s.openCalled = true
	if s.openErr != nil {
		return nil, s.openErr
	}
	if s.adapters != nil {
		return s.adapters, nil
	}
	return &migrationsource.SourceAdapters{}, nil
}

func (s *stubSourceModule) Capabilities(p providers.Provider) map[migrationsource.Capability]bool {
	return map[migrationsource.Capability]bool{
		migrationsource.CapabilityLabels:  p.SupportsLabels(),
		migrationsource.CapabilityCalDAV:  p.SupportsCalDAV(),
		migrationsource.CapabilityCardDAV: p.SupportsCardDAV(),
		migrationsource.CapabilityAPI:     p.SupportsAPI(),
	}
}

func (s *stubSourceModule) DiscoverMetadata(_ context.Context, p providers.Provider) (*migrationsource.SourceMetadata, error) {
	s.metaCalled = true
	if s.metaErr != nil {
		return nil, s.metaErr
	}
	if s.metadata != nil {
		return s.metadata, nil
	}
	return &migrationsource.SourceMetadata{
		ProviderSlug: p.Slug(),
		ProviderName: p.Name(),
		Capabilities: s.Capabilities(p),
		Endpoints:    map[string]string{"imap": p.IMAPEndpoint()},
		Counts:       map[string]int{},
	}, nil
}

type stubDestModule struct {
	connectErr    error
	connectCalled bool
	lastCfg       migrationdest.Config
	adapters      *migrationdest.DestinationAdapters
}

func (s *stubDestModule) Validate(_ migrationdest.Config) error { return nil }

func (s *stubDestModule) Connect(_ context.Context, cfg migrationdest.Config) (*migrationdest.DestinationAdapters, error) {
	s.connectCalled = true
	s.lastCfg = cfg
	if s.connectErr != nil {
		return nil, s.connectErr
	}
	if s.adapters != nil {
		return s.adapters, nil
	}
	return &migrationdest.DestinationAdapters{}, nil
}

func (s *stubDestModule) Capabilities(_ migrationdest.Config) map[migrationdest.Capability]bool {
	return map[migrationdest.Capability]bool{migrationdest.CapabilityIMAP: true}
}

type stubProgressReporter struct{}

func (stubProgressReporter) Start() error                  { return nil }
func (stubProgressReporter) SetOverall(int)                {}
func (stubProgressReporter) StartFolder(string, int)       {}
func (stubProgressReporter) UpdateFolder(string, int, int) {}
func (stubProgressReporter) CompleteFolder(string)         {}
func (stubProgressReporter) Stop()                         {}

type stubMigrationSync struct {
	previewCalled bool
	executeCalled bool
	lastCfg       migrationsync.Config
	previewResult *migrationsync.PreviewResult
	executeResult *migrationsync.ExecuteResult
}

func (s *stubMigrationSync) Preview(_ context.Context) (*migrationsync.PreviewResult, error) {
	s.previewCalled = true
	if s.previewResult != nil {
		return s.previewResult, nil
	}
	return &migrationsync.PreviewResult{
		Folders:        []migrationsync.FolderPreview{{Name: "INBOX", Messages: 3, MappedTo: "INBOX"}},
		TotalFolders:   1,
		TotalMessages:  3,
		TotalCalEvents: 2,
		TotalContacts:  4,
	}, nil
}

func (s *stubMigrationSync) Execute(_ context.Context) (*migrationsync.ExecuteResult, error) {
	s.executeCalled = true
	if s.executeResult != nil {
		return s.executeResult, nil
	}
	return &migrationsync.ExecuteResult{
		MessagesMigrated:  3,
		CalEventsMigrated: 2,
		ContactsCreated:   4,
	}, nil
}

type stubFlowUI struct {
	inputs     []string
	inputIdx   int
	confirmVal bool
	warnings   []string
	successes  []string
}

func (u *stubFlowUI) Header(_ string)    {}
func (u *stubFlowUI) Section(_ string)   {}
func (u *stubFlowUI) Info(_ string)      {}
func (u *stubFlowUI) Box(_, _ string)    {}
func (u *stubFlowUI) Table(_ [][]string) {}
func (u *stubFlowUI) Line(_ string)      {}
func (u *stubFlowUI) Warning(msg string) { u.warnings = append(u.warnings, msg) }
func (u *stubFlowUI) Success(msg string) { u.successes = append(u.successes, msg) }
func (u *stubFlowUI) AskInput(_ string, _ bool) (string, error) {
	if u.inputIdx >= len(u.inputs) {
		return "", errors.New("unexpected input prompt")
	}
	v := u.inputs[u.inputIdx]
	u.inputIdx++
	return v, nil
}
func (u *stubFlowUI) Confirm(_ string, _ bool) (bool, error) { return u.confirmVal, nil }

func newTestConfig(t *testing.T, apply bool) *MigrationConfig {
	t.Helper()
	return &MigrationConfig{
		Provider:  &providers.GenericProvider{IMAPHost: "imap.example.com", Username: "src@example.com", UseTLS: true},
		Apply:     apply,
		StatePath: filepath.Join(t.TempDir(), "state.json"),
		BatchSize: 25,
	}
}

func TestFlow_DryRun(t *testing.T) {
	src := &stubSourceModule{}
	dest := &stubDestModule{}
	syncStub := &stubMigrationSync{
		previewResult: &migrationsync.PreviewResult{
			Folders:        []migrationsync.FolderPreview{{Name: "INBOX", Messages: 3, MappedTo: "INBOX"}},
			TotalFolders:   1,
			TotalMessages:  3,
			Calendars:      []migrationsync.CalendarPreview{{Name: "Personal", EventCount: 2}},
			AddressBooks:   []migrationsync.AddressBookPreview{{Name: "Contacts", ContactCount: 4}},
			VCFContacts:    1,
			ICSEvents:      1,
			TotalCalEvents: 3,
			TotalContacts:  5,
		},
	}
	ui := &stubFlowUI{inputs: []string{"dest@darkpipe.test", "secret"}}
	progressCalled := false

	flow := NewFlow(FlowDeps{
		Source: src,
		Dest:   dest,
		NewSync: func(cfg migrationsync.Config) (migrationsync.Module, error) {
			syncStub.lastCfg = cfg
			return syncStub, nil
		},
		NewProgress: func() migrationsync.ProgressReporter {
			progressCalled = true
			return stubProgressReporter{}
		},
		UI: ui,
	})

	cfg := newTestConfig(t, false)
	cfg.VCFFile = "contacts.vcf"
	cfg.ICSFile = "events.ics"
	if err := flow.Run(context.Background(), cfg); err != nil {
		t.Fatalf("Flow.Run error: %v", err)
	}

	if !src.authCalled || !src.metaCalled || !src.openCalled {
		t.Fatalf("expected source auth/meta/open to be called, got auth=%v meta=%v open=%v", src.authCalled, src.metaCalled, src.openCalled)
	}
	if !dest.connectCalled || dest.lastCfg.DestUser != "dest@darkpipe.test" {
		t.Fatalf("expected dest connect with prompted user, got called=%v user=%q", dest.connectCalled, dest.lastCfg.DestUser)
	}
	if cfg.SourceUser != "src@example.com" {
		t.Fatalf("expected SourceUser from provider.SourceUser(), got %q", cfg.SourceUser)
	}
	if !syncStub.previewCalled || syncStub.executeCalled {
		t.Fatalf("expected preview=true execute=false, got preview=%v execute=%v", syncStub.previewCalled, syncStub.executeCalled)
	}
	if syncStub.lastCfg.BatchSize != 25 {
		t.Fatalf("expected batch size 25, got %d", syncStub.lastCfg.BatchSize)
	}
	if !progressCalled {
		t.Fatalf("expected injected NewProgress to be called")
	}
	if syncStub.lastCfg.VCFFile != "contacts.vcf" || syncStub.lastCfg.ICSFile != "events.ics" {
		t.Fatalf("expected VCF/ICS paths forwarded, got vcf=%q ics=%q", syncStub.lastCfg.VCFFile, syncStub.lastCfg.ICSFile)
	}
}

func TestFlow_LabelsAsKeywordsWiring(t *testing.T) {
	tests := []struct {
		name            string
		provider        providers.Provider
		labelsAsFolders bool
		wantKeywords    bool
	}{
		{
			name:            "gmail default enables LabelsAsKeywords",
			provider:        &providers.GmailProvider{Email: "user@gmail.com"},
			labelsAsFolders: false,
			wantKeywords:    true,
		},
		{
			name:            "gmail with --labels-as-folders disables LabelsAsKeywords",
			provider:        &providers.GmailProvider{Email: "user@gmail.com"},
			labelsAsFolders: true,
			wantKeywords:    false,
		},
		{
			name:            "generic provider disables LabelsAsKeywords",
			provider:        &providers.GenericProvider{IMAPHost: "imap.example.com", Username: "src@example.com", UseTLS: true},
			labelsAsFolders: false,
			wantKeywords:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			syncStub := &stubMigrationSync{}
			flow := NewFlow(FlowDeps{
				Source: &stubSourceModule{},
				Dest:   &stubDestModule{},
				NewSync: func(cfg migrationsync.Config) (migrationsync.Module, error) {
					syncStub.lastCfg = cfg
					return syncStub, nil
				},
				NewProgress: func() migrationsync.ProgressReporter { return stubProgressReporter{} },
				UI:          &stubFlowUI{},
			})

			cfg := newTestConfig(t, false)
			cfg.Provider = tt.provider
			cfg.LabelsAsFolders = tt.labelsAsFolders
			cfg.DestUser = "dest@darkpipe.test"
			cfg.DestPass = "secret"

			if err := flow.Run(context.Background(), cfg); err != nil {
				t.Fatalf("Flow.Run error: %v", err)
			}
			if syncStub.lastCfg.LabelsAsKeywords != tt.wantKeywords {
				t.Fatalf("LabelsAsKeywords = %v, want %v", syncStub.lastCfg.LabelsAsKeywords, tt.wantKeywords)
			}
			if syncStub.lastCfg.LabelsAsFolders != tt.labelsAsFolders {
				t.Fatalf("LabelsAsFolders = %v, want %v", syncStub.lastCfg.LabelsAsFolders, tt.labelsAsFolders)
			}
		})
	}
}

func TestFlow_ApplyConfirmedAndCancelled(t *testing.T) {
	t.Run("confirmed", func(t *testing.T) {
		syncStub := &stubMigrationSync{}
		ui := &stubFlowUI{confirmVal: true}
		flow := NewFlow(FlowDeps{
			Source: &stubSourceModule{},
			Dest:   &stubDestModule{},
			NewSync: func(cfg migrationsync.Config) (migrationsync.Module, error) {
				syncStub.lastCfg = cfg
				return syncStub, nil
			},
			NewProgress: func() migrationsync.ProgressReporter { return stubProgressReporter{} },
			UI:          ui,
		})
		cfg := newTestConfig(t, true)
		cfg.DestUser = "dest@darkpipe.test"
		cfg.DestPass = "secret"

		if err := flow.Run(context.Background(), cfg); err != nil {
			t.Fatalf("Flow.Run error: %v", err)
		}
		if !syncStub.executeCalled {
			t.Fatalf("expected Execute to be called when confirmed")
		}
		if len(ui.successes) == 0 {
			t.Fatalf("expected success message after migration")
		}
	})

	t.Run("cancelled", func(t *testing.T) {
		syncStub := &stubMigrationSync{}
		ui := &stubFlowUI{confirmVal: false}
		flow := NewFlow(FlowDeps{
			Source: &stubSourceModule{},
			Dest:   &stubDestModule{},
			NewSync: func(cfg migrationsync.Config) (migrationsync.Module, error) {
				syncStub.lastCfg = cfg
				return syncStub, nil
			},
			NewProgress: func() migrationsync.ProgressReporter { return stubProgressReporter{} },
			UI:          ui,
		})
		cfg := newTestConfig(t, true)
		cfg.DestUser = "dest@darkpipe.test"
		cfg.DestPass = "secret"

		if err := flow.Run(context.Background(), cfg); err != nil {
			t.Fatalf("Flow.Run error: %v", err)
		}
		if syncStub.executeCalled {
			t.Fatalf("expected Execute not to be called when cancelled")
		}
	})
}

func TestFlow_ErrorPropagation(t *testing.T) {
	t.Run("auth failure", func(t *testing.T) {
		src := &stubSourceModule{authErr: errors.New("bad creds")}
		dest := &stubDestModule{}
		flow := NewFlow(FlowDeps{Source: src, Dest: dest, UI: &stubFlowUI{}})

		err := flow.Run(context.Background(), newTestConfig(t, false))
		if err == nil || !strings.Contains(err.Error(), "provider authentication failed") {
			t.Fatalf("expected auth error, got %v", err)
		}
		if src.openCalled || dest.connectCalled {
			t.Fatalf("expected downstream steps skipped on auth failure")
		}
	})

	t.Run("dest connect failure", func(t *testing.T) {
		dest := &stubDestModule{connectErr: errors.New("dial refused")}
		syncStub := &stubMigrationSync{}
		flow := NewFlow(FlowDeps{
			Source: &stubSourceModule{},
			Dest:   dest,
			NewSync: func(cfg migrationsync.Config) (migrationsync.Module, error) {
				syncStub.lastCfg = cfg
				return syncStub, nil
			},
			NewProgress: func() migrationsync.ProgressReporter { return stubProgressReporter{} },
			UI:          &stubFlowUI{},
		})
		cfg := newTestConfig(t, false)
		cfg.DestUser = "dest@darkpipe.test"
		cfg.DestPass = "secret"

		err := flow.Run(context.Background(), cfg)
		if err == nil || !strings.Contains(err.Error(), "destination connection failed") {
			t.Fatalf("expected dest connection error, got %v", err)
		}
		if syncStub.previewCalled {
			t.Fatalf("expected preview skipped on dest failure")
		}
	})
}
