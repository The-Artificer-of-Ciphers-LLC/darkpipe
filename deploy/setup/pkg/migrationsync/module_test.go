// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package migrationsync

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/darkpipe/darkpipe/deploy/setup/pkg/providers"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
	"github.com/emersion/go-webdav/caldav"
	"github.com/emersion/go-webdav/carddav"
)

type recordedProgress struct {
	mu             sync.Mutex
	started        bool
	stopped        bool
	overall        int
	foldersStarted []string
	foldersDone    []string
	updates        int
}

func (p *recordedProgress) Start() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.started = true
	return nil
}

func (p *recordedProgress) SetOverall(total int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.overall = total
}

func (p *recordedProgress) StartFolder(name string, _ int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.foldersStarted = append(p.foldersStarted, name)
}

func (p *recordedProgress) UpdateFolder(_ string, _, _ int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.updates++
}

func (p *recordedProgress) CompleteFolder(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.foldersDone = append(p.foldersDone, name)
}

func (p *recordedProgress) Stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopped = true
}

func startLoopbackIMAP(t *testing.T, user, pass string) (*imapmemserver.Server, *imapclient.Client) {
	t.Helper()

	mem := imapmemserver.New()
	mem.AddUser(imapmemserver.NewUser(user, pass))

	srv := imapserver.New(&imapserver.Options{
		NewSession: func(_ *imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		InsecureAuth: true,
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
		_ = srv.Close()
	})

	go func() {
		_ = srv.Serve(ln)
	}()

	client, err := imapclient.DialInsecure(ln.Addr().String(), nil)
	if err != nil {
		t.Fatalf("dial imap: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	if err := client.Login(user, pass).Wait(); err != nil {
		t.Fatalf("login imap: %v", err)
	}
	return mem, client
}

func appendRawMessage(t *testing.T, c *imapclient.Client, mailbox, raw string, flags ...imap.Flag) {
	t.Helper()
	_ = c.Create(mailbox, nil).Wait()
	cmd := c.Append(mailbox, int64(len(raw)), &imap.AppendOptions{
		Flags: flags,
		Time:  time.Date(2026, 2, 14, 12, 0, 0, 0, time.UTC),
	})
	if _, err := cmd.Write([]byte(raw)); err != nil {
		t.Fatalf("append write: %v", err)
	}
	if err := cmd.Close(); err != nil {
		t.Fatalf("append close: %v", err)
	}
	if _, err := cmd.Wait(); err != nil {
		t.Fatalf("append wait: %v", err)
	}
}

func fetchMailboxFlags(t *testing.T, c *imapclient.Client, mailbox string) [][]imap.Flag {
	t.Helper()
	sel, err := c.Select(mailbox, &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		t.Fatalf("select %q: %v", mailbox, err)
	}
	if sel.NumMessages == 0 {
		return nil
	}
	var seq imap.SeqSet
	seq.AddRange(1, sel.NumMessages)
	msgs, err := c.Fetch(seq, &imap.FetchOptions{Flags: true}).Collect()
	if err != nil {
		t.Fatalf("fetch %q: %v", mailbox, err)
	}
	out := make([][]imap.Flag, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.Flags)
	}
	return out
}

func newMockCalDAVServer(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var puts []string

	icsBody := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Test//EN\r\nBEGIN:VEVENT\r\nUID:cal-evt-1\r\nDTSTAMP:20260214T100000Z\r\nSUMMARY:Standup\r\nDTSTART:20260214T100000Z\r\nDTEND:20260214T103000Z\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)

		switch r.Method {
		case "PROPFIND":
			w.Header().Set("Content-Type", "application/xml; charset=utf-8")
			w.WriteHeader(http.StatusMultiStatus)
			if strings.Contains(body, "calendar-home-set") {
				_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:response>
    <D:href>/principals/user/</D:href>
    <D:propstat>
      <D:prop><C:calendar-home-set><D:href>/calendars/user/</D:href></C:calendar-home-set></D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
</D:multistatus>`))
				return
			}
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:response>
    <D:href>/calendars/user/work/</D:href>
    <D:propstat>
      <D:prop>
        <D:resourcetype><D:collection/><C:calendar/></D:resourcetype>
        <D:displayname>Work</D:displayname>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
</D:multistatus>`))
		case "REPORT":
			w.Header().Set("Content-Type", "application/xml; charset=utf-8")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:response>
    <D:href>/calendars/user/work/cal-evt-1.ics</D:href>
    <D:propstat>
      <D:prop>
        <D:getetag>"1"</D:getetag>
        <C:calendar-data>` + icsBody + `</C:calendar-data>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
</D:multistatus>`))
		case "PUT":
			mu.Lock()
			puts = append(puts, r.URL.Path)
			mu.Unlock()
			w.Header().Set("ETag", `"2"`)
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &puts
}

func newMockCardDAVServer(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var puts []string

	vcfBody := "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:Alice Example\r\nEMAIL:alice@example.com\r\nEND:VCARD\r\n"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)

		switch r.Method {
		case "PROPFIND":
			w.Header().Set("Content-Type", "application/xml; charset=utf-8")
			w.WriteHeader(http.StatusMultiStatus)
			if strings.Contains(body, "addressbook-home-set") {
				_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:carddav">
  <D:response>
    <D:href>/principals/user/</D:href>
    <D:propstat>
      <D:prop><C:addressbook-home-set><D:href>/addressbooks/user/</D:href></C:addressbook-home-set></D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
</D:multistatus>`))
				return
			}
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:carddav">
  <D:response>
    <D:href>/addressbooks/user/contacts/</D:href>
    <D:propstat>
      <D:prop>
        <D:resourcetype><D:collection/><C:addressbook/></D:resourcetype>
        <D:displayname>Contacts</D:displayname>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
</D:multistatus>`))
		case "REPORT":
			w.Header().Set("Content-Type", "application/xml; charset=utf-8")
			w.WriteHeader(http.StatusMultiStatus)
			if strings.Contains(r.URL.Path, "Contacts") || strings.HasPrefix(r.URL.Path, "/default/") {
				// Destination starts empty.
				_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><D:multistatus xmlns:D="DAV:"/>`))
				return
			}
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:carddav">
  <D:response>
    <D:href>/addressbooks/user/contacts/alice.vcf</D:href>
    <D:propstat>
      <D:prop>
        <D:getetag>"1"</D:getetag>
        <C:address-data>` + vcfBody + `</C:address-data>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
</D:multistatus>`))
		case "PUT":
			mu.Lock()
			puts = append(puts, r.URL.Path)
			mu.Unlock()
			w.Header().Set("ETag", `"2"`)
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &puts
}

func TestModule_MultiProtocolPreviewExecuteAndResume(t *testing.T) {
	_, srcIMAP := startLoopbackIMAP(t, "src@example.com", "pass")
	_, dstIMAP := startLoopbackIMAP(t, "dst@example.com", "pass")

	appendRawMessage(t, srcIMAP, "INBOX", "Message-ID: <msg-1@example.com>\r\nSubject: Hello\r\n\r\nBody\r\n", imap.FlagSeen)
	appendRawMessage(t, srcIMAP, "My Label", "Message-ID: <msg-2@example.com>\r\nSubject: Labeled\r\n\r\nBody\r\n", imap.FlagSeen)

	srcCalSrv, _ := newMockCalDAVServer(t)
	dstCalSrv, calPuts := newMockCalDAVServer(t)
	srcCalClient, err := caldav.NewClient(http.DefaultClient, srcCalSrv.URL+"/principals/user/")
	if err != nil {
		t.Fatalf("new src caldav: %v", err)
	}
	dstCalClient, err := caldav.NewClient(http.DefaultClient, dstCalSrv.URL+"/principals/user/")
	if err != nil {
		t.Fatalf("new dst caldav: %v", err)
	}

	srcCardSrv, _ := newMockCardDAVServer(t)
	dstCardSrv, cardPuts := newMockCardDAVServer(t)
	srcCardClient, err := carddav.NewClient(http.DefaultClient, srcCardSrv.URL+"/principals/user/")
	if err != nil {
		t.Fatalf("new src carddav: %v", err)
	}
	dstCardClient, err := carddav.NewClient(http.DefaultClient, dstCardSrv.URL+"/principals/user/")
	if err != nil {
		t.Fatalf("new dst carddav: %v", err)
	}

	tmpDir := t.TempDir()
	vcfPath := filepath.Join(tmpDir, "extra.vcf")
	if err := os.WriteFile(vcfPath, []byte("BEGIN:VCARD\r\nVERSION:3.0\r\nFN:Bob\r\nEMAIL:bob@example.com\r\nEND:VCARD\r\n"), 0600); err != nil {
		t.Fatalf("write vcf: %v", err)
	}
	icsPath := filepath.Join(tmpDir, "extra.ics")
	if err := os.WriteFile(icsPath, []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:ics-evt-1\r\nDTSTAMP:20260214T100000Z\r\nSUMMARY:Extra\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"), 0600); err != nil {
		t.Fatalf("write ics: %v", err)
	}

	statePath := filepath.Join(tmpDir, "state.json")
	prog := &recordedProgress{}

	cfg := Config{
		Provider:         &providers.GmailProvider{Email: "src@example.com"},
		LabelsAsFolders:  false,
		LabelsAsKeywords: true,
		StatePath:        statePath,
		ContactsMode:     "append",
		BatchSize:        10,
		SourceUser:       "src@example.com",
		DestUser:         "dst@example.com",
		VCFFile:          vcfPath,
		ICSFile:          icsPath,
		SourceIMAP:       srcIMAP,
		DestIMAP:         dstIMAP,
		SourceCalDAV:     srcCalClient,
		DestCalDAV:       dstCalClient,
		SourceCardDAV:    srcCardClient,
		DestCardDAV:      dstCardClient,
		Progress:         prog,
	}

	mod, err := New(cfg)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	preview, err := mod.Preview(context.Background())
	if err != nil {
		t.Fatalf("Preview failed: %v", err)
	}
	if preview.TotalMessages != 2 || preview.TotalFolders < 2 {
		t.Fatalf("unexpected IMAP preview: %+v", preview)
	}
	if preview.TotalCalEvents != 2 || preview.ICSEvents != 1 {
		t.Fatalf("unexpected CalDAV/ICS preview: %+v", preview)
	}
	if preview.TotalContacts != 2 || preview.VCFContacts != 1 {
		t.Fatalf("unexpected CardDAV/VCF preview: %+v", preview)
	}

	execRes, err := mod.Execute(context.Background())
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if execRes.MessagesMigrated != 2 || execRes.MessagesErrors != 0 {
		t.Fatalf("unexpected IMAP execute result: %+v", execRes)
	}
	if execRes.CalEventsMigrated != 2 || execRes.CalEventsErrors != 0 {
		t.Fatalf("unexpected CalDAV/ICS execute result: %+v", execRes)
	}
	if execRes.ContactsCreated != 2 || execRes.ContactsErrors != 0 {
		t.Fatalf("unexpected CardDAV/VCF execute result: %+v", execRes)
	}
	if len(*calPuts) != 2 || len(*cardPuts) != 2 {
		t.Fatalf("expected 2 cal PUTs and 2 card PUTs, got cal=%d card=%d", len(*calPuts), len(*cardPuts))
	}

	// Verify LabelsAsKeywords applied My_Label keyword atom on destination IMAP.
	labelFlags := fetchMailboxFlags(t, dstIMAP, "My Label")
	if len(labelFlags) != 1 {
		t.Fatalf("expected 1 message in My Label, got %d", len(labelFlags))
	}
	hasKeyword := false
	for _, f := range labelFlags[0] {
		if strings.EqualFold(string(f), "My_Label") {
			hasKeyword = true
		}
	}
	if !hasKeyword {
		t.Fatalf("expected My_Label keyword on destination message, got flags %v", labelFlags[0])
	}

	// Verify ProgressReporter was invoked.
	if !prog.started || !prog.stopped || prog.overall == 0 || len(prog.foldersStarted) == 0 || len(prog.foldersDone) == 0 || prog.updates == 0 {
		t.Fatalf("expected progress callbacks to be invoked, got %+v", prog)
	}

	// Second run with same statePath should skip all already-migrated items.
	mod2, err := New(cfg)
	if err != nil {
		t.Fatalf("New (resume) failed: %v", err)
	}
	execRes2, err := mod2.Execute(context.Background())
	if err != nil {
		t.Fatalf("Execute (resume) failed: %v", err)
	}
	if execRes2.MessagesMigrated != 0 || execRes2.MessagesSkipped != 2 {
		t.Fatalf("expected 2 skipped IMAP messages on resume, got %+v", execRes2)
	}
	if execRes2.CalEventsMigrated != 0 || execRes2.CalEventsSkipped != 2 {
		t.Fatalf("expected 2 skipped CalDAV/ICS events on resume, got %+v", execRes2)
	}
	if execRes2.ContactsCreated != 0 || execRes2.ContactsSkipped != 2 {
		t.Fatalf("expected 2 skipped CardDAV/VCF contacts on resume, got %+v", execRes2)
	}
}

func TestModule_LabelsAsFoldersSuppressesKeywords(t *testing.T) {
	_, srcIMAP := startLoopbackIMAP(t, "src@example.com", "pass")
	_, dstIMAP := startLoopbackIMAP(t, "dst@example.com", "pass")

	appendRawMessage(t, srcIMAP, "My Label", "Message-ID: <msg-folder@example.com>\r\nSubject: Folder\r\n\r\nBody\r\n", imap.FlagSeen)

	mod, err := New(Config{
		Provider:         &providers.GmailProvider{Email: "src@example.com"},
		LabelsAsFolders:  true,
		LabelsAsKeywords: true, // Should be suppressed when LabelsAsFolders=true
		StatePath:        filepath.Join(t.TempDir(), "state.json"),
		SourceIMAP:       srcIMAP,
		DestIMAP:         dstIMAP,
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	if _, err := mod.Execute(context.Background()); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	flags := fetchMailboxFlags(t, dstIMAP, "My Label")
	if len(flags) != 1 {
		t.Fatalf("expected 1 message in My Label, got %d", len(flags))
	}
	for _, f := range flags[0] {
		if f == imap.Flag("My_Label") {
			t.Fatalf("did not expect My_Label keyword when LabelsAsFolders=true, got %v", flags[0])
		}
	}
}
