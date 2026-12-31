// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package mailmigrate

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/emersion/go-ical"
	"github.com/emersion/go-vcard"
	"github.com/emersion/go-webdav/caldav"
	"github.com/emersion/go-webdav/carddav"
)

// VCFImportResult holds the result of importing a VCF file.
type VCFImportResult struct {
	Total   int
	Created int
	Merged  int
	Skipped int
	Errors  int
}

// VCFDryRunResult holds the result of a VCF dry-run.
type VCFDryRunResult struct {
	Total        int
	WithEmail    int
	WithoutEmail int
}

// ICSImportResult holds the result of importing an ICS file.
type ICSImportResult struct {
	Total    int
	Imported int
	Skipped  int
	Errors   int
}

// ICSDryRunResult holds the result of an ICS dry-run.
type ICSDryRunResult struct {
	Total int
}

// ImportVCF imports contacts from a VCF file to a CardDAV server.
func ImportVCF(ctx context.Context, filePath string, dest *carddav.Client, destPath string, state *MigrationState, statePath string, mergeMode string, onProgress func(current, total int)) (*VCFImportResult, error) {
	cards, err := parseVCFFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to parse VCF file: %w", err)
	}

	counts := upsertContacts(ctx, dest, destPath, cards, state, mergeMode, onProgress)
	return &VCFImportResult{
		Total:   len(cards),
		Created: counts.created,
		Merged:  counts.merged,
		Skipped: counts.skipped,
		Errors:  counts.errors,
	}, nil
}

// DryRunVCF analyzes a VCF file without importing.
func DryRunVCF(filePath string) (*VCFDryRunResult, error) {
	cards, err := parseVCFFile(filePath)
	if err != nil {
		return nil, err
	}

	result := &VCFDryRunResult{
		Total: len(cards),
	}

	for _, card := range cards {
		email := extractPrimaryEmail(card)
		if email != "" {
			result.WithEmail++
		} else {
			result.WithoutEmail++
		}
	}

	return result, nil
}

// ImportICS imports calendar events from an ICS file to a CalDAV server.
func ImportICS(ctx context.Context, filePath string, dest *caldav.Client, destPath string, state *MigrationState, statePath string, onProgress func(current, total int)) (*ICSImportResult, error) {
	calendars, err := parseICSFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to parse ICS file: %w", err)
	}

	var wrappedEvents []*ical.Calendar
	for _, srcCal := range calendars {
		for _, comp := range srcCal.Children {
			if comp.Name == "VEVENT" {
				cal := ical.NewCalendar()
				cal.Props.SetText("VERSION", "2.0")
				cal.Props.SetText("PRODID", "-//DarkPipe//Mail Migration//EN")
				cal.Children = append(cal.Children, comp)
				wrappedEvents = append(wrappedEvents, cal)
			}
		}
	}

	counts := upsertCalendarEvents(ctx, dest, destPath, wrappedEvents, state, onProgress)
	return &ICSImportResult{
		Total:    len(wrappedEvents),
		Imported: counts.migrated,
		Skipped:  counts.skipped,
		Errors:   counts.errors,
	}, nil
}

// DryRunICS analyzes an ICS file without importing.
func DryRunICS(filePath string) (*ICSDryRunResult, error) {
	calendars, err := parseICSFile(filePath)
	if err != nil {
		return nil, err
	}

	// Count events
	eventCount := 0
	for _, cal := range calendars {
		for _, comp := range cal.Children {
			if comp.Name == "VEVENT" {
				eventCount++
			}
		}
	}

	return &ICSDryRunResult{
		Total: eventCount,
	}, nil
}

// parseVCFFile parses a VCF file that may contain multiple vCards.
func parseVCFFile(path string) ([]vcard.Card, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var cards []vcard.Card
	decoder := vcard.NewDecoder(strings.NewReader(string(data)))

	for {
		card, err := decoder.Decode()
		if err != nil {
			// End of file or error
			break
		}
		cards = append(cards, card)
	}

	return cards, nil
}

// parseICSFile parses an ICS file.
func parseICSFile(path string) ([]*ical.Calendar, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var calendars []*ical.Calendar
	decoder := ical.NewDecoder(strings.NewReader(string(data)))

	for {
		cal, err := decoder.Decode()
		if err != nil {
			// End of file or error
			break
		}
		calendars = append(calendars, cal)
	}

	return calendars, nil
}
