// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package mailmigrate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/emersion/go-ical"
	"github.com/emersion/go-webdav/caldav"
)

func TestExtractEventUID(t *testing.T) {
	tests := []struct {
		name    string
		ical    string
		wantUID string
		wantErr bool
	}{
		{
			name: "valid event with UID",
			ical: `BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//Test//Test//EN
BEGIN:VEVENT
UID:test-event-123
SUMMARY:Test Event
DTSTART:20260214T100000Z
DTEND:20260214T110000Z
END:VEVENT
END:VCALENDAR`,
			wantUID: "test-event-123",
			wantErr: false,
		},
		{
			name: "event without UID",
			ical: `BEGIN:VCALENDAR
VERSION:2.0
BEGIN:VEVENT
SUMMARY:Test Event
END:VEVENT
END:VCALENDAR`,
			wantUID: "",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dec := ical.NewDecoder(strings.NewReader(tt.ical))
			cal, err := dec.Decode()
			if err != nil {
				t.Fatalf("failed to decode iCal: %v", err)
			}

			uid, err := extractEventUID(cal)
			if (err != nil) != tt.wantErr {
				t.Errorf("extractEventUID() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if uid != tt.wantUID {
				t.Errorf("extractEventUID() = %v, want %v", uid, tt.wantUID)
			}
		})
	}
}

func TestCalDAVStateIntegration(t *testing.T) {
	// Test that CalDAV operations integrate with state tracking
	state := &MigrationState{
		CalEvents: make(map[string]bool),
	}

	uid := "test-event-123"

	// Initially not migrated
	if state.IsCalEventMigrated(uid) {
		t.Error("expected event to not be migrated initially")
	}

	// Mark as migrated
	if err := state.MarkCalEventMigrated(uid); err != nil {
		t.Fatalf("failed to mark event as migrated: %v", err)
	}

	// Now should be migrated
	if !state.IsCalEventMigrated(uid) {
		t.Error("expected event to be migrated after marking")
	}
}

func TestCalDAVSyncAndImportICS_SharedUpsertAndResume(t *testing.T) {
	var mu sync.Mutex
	var putPaths []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "REPORT":
			w.Header().Set("Content-Type", "application/xml; charset=utf-8")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:response>
    <D:href>/src/evt-1.ics</D:href>
    <D:propstat><D:prop><D:getetag>"1"</D:getetag><C:calendar-data>BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//Test//EN
BEGIN:VEVENT
UID:evt-1
DTSTAMP:20260214T100000Z
SUMMARY:Sync Event
END:VEVENT
END:VCALENDAR</C:calendar-data></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat>
  </D:response>
</D:multistatus>`))
		case "PUT":
			mu.Lock()
			putPaths = append(putPaths, r.URL.Path)
			mu.Unlock()
			w.Header().Set("ETag", `"2"`)
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	srcClient, err := caldav.NewClient(http.DefaultClient, srv.URL)
	if err != nil {
		t.Fatalf("new src caldav: %v", err)
	}
	dstClient, err := caldav.NewClient(http.DefaultClient, srv.URL)
	if err != nil {
		t.Fatalf("new dst caldav: %v", err)
	}

	statePath := filepath.Join(t.TempDir(), "state.json")
	state, err := NewMigrationState(statePath)
	if err != nil {
		t.Fatalf("NewMigrationState: %v", err)
	}

	calSync := NewCalDAVSync(srcClient, dstClient, state, statePath)
	syncRes, err := calSync.SyncCalendar(context.Background(), "/src", "/dest")
	if err != nil {
		t.Fatalf("SyncCalendar: %v", err)
	}
	if syncRes.Migrated != 1 || syncRes.Errors != 0 {
		t.Fatalf("unexpected SyncCalendar result: %+v", syncRes)
	}

	// ImportICS with same state: skips evt-1, imports evt-2.
	icsPath := filepath.Join(t.TempDir(), "events.ics")
	icsContent := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:evt-1\r\nDTSTAMP:20260214T100000Z\r\nSUMMARY:Dup\r\nEND:VEVENT\r\n" +
		"BEGIN:VEVENT\r\nUID:evt-2\r\nDTSTAMP:20260214T110000Z\r\nSUMMARY:New\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	if err := os.WriteFile(icsPath, []byte(icsContent), 0600); err != nil {
		t.Fatalf("write ics: %v", err)
	}

	icsRes, err := ImportICS(context.Background(), icsPath, dstClient, "/dest", state, statePath, nil)
	if err != nil {
		t.Fatalf("ImportICS: %v", err)
	}
	if icsRes.Skipped != 1 || icsRes.Imported != 1 || icsRes.Errors != 0 {
		t.Fatalf("unexpected ImportICS result: %+v", icsRes)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(putPaths) != 2 {
		t.Fatalf("expected 2 total PUTs (evt-1 from CalDAV, evt-2 from ICS), got %v", putPaths)
	}
}
