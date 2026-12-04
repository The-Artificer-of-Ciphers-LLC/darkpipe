// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProfileServerQRURL(t *testing.T) {
	got, err := profileServerQRURL("https://profiles.example.com/base/", "test+device@example.com")
	if err != nil {
		t.Fatalf("profileServerQRURL failed: %v", err)
	}
	want := "https://profiles.example.com/base/qr/generate?email=test%2Bdevice%40example.com"
	if got != want {
		t.Fatalf("URL = %q, want %q", got, want)
	}
}

func TestProfileServerQRURLRequiresAbsoluteURL(t *testing.T) {
	_, err := profileServerQRURL("profiles.example.com", "test@example.com")
	if err == nil {
		t.Fatal("err = nil, want invalid URL error")
	}
}

func TestRunQRServerMode(t *testing.T) {
	t.Setenv("ADMIN_USER", "admin")
	t.Setenv("ADMIN_PASSWORD", "secret")

	pngPayload := []byte("\x89PNG\r\n\x1a\nfake-png")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "admin" || pass != "secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/qr/generate" || r.URL.Query().Get("email") != "user@example.com" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngPayload)
	}))
	defer srv.Close()

	outFile := filepath.Join(t.TempDir(), "qr.png")
	var stdout, stderr bytes.Buffer
	err := runQR([]string{"--server", srv.URL, "--out", outFile, "--json", "user@example.com"}, &stdout, &stderr, srv.Client())
	if err != nil {
		t.Fatalf("runQR(--server) error = %v", err)
	}

	gotBytes, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", outFile, err)
	}
	if !bytes.Equal(gotBytes, pngPayload) {
		t.Fatalf("written PNG mismatch: got %q, want %q", gotBytes, pngPayload)
	}

	var result map[string]string
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v", err)
	}
	if result["email"] != "user@example.com" || result["output_path"] != outFile {
		t.Fatalf("unexpected JSON output: %+v", result)
	}

	// Omitting --out in server mode returns an error instead of exiting.
	stdout.Reset()
	stderr.Reset()
	if err := runQR([]string{"--server", srv.URL, "user@example.com"}, &stdout, &stderr, srv.Client()); err == nil {
		t.Fatal("expected error when --out is omitted in --server mode")
	}
}

func TestRunQRLocalMode(t *testing.T) {
	t.Setenv("MAIL_HOSTNAME", "mail.example.com")
	t.Setenv("PROFILE_SERVER_URL", "")

	outFile := filepath.Join(t.TempDir(), "local-qr.png")
	var stdout, stderr bytes.Buffer
	err := runQR([]string{"--out", outFile, "--json", "local@example.com"}, &stdout, &stderr, nil)
	if err != nil {
		t.Fatalf("runQR(local --out --json) error = %v", err)
	}

	info, err := os.Stat(outFile)
	if err != nil || info.Size() == 0 {
		t.Fatalf("expected non-empty PNG file at %s, err=%v", outFile, err)
	}

	var result map[string]string
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v", err)
	}
	if result["email"] != "local@example.com" || !strings.Contains(result["url"], "https://mail.example.com/profile/download?token=") {
		t.Fatalf("unexpected JSON output: %+v", result)
	}

	// Missing email argument returns an error.
	stdout.Reset()
	stderr.Reset()
	if err := runQR([]string{}, &stdout, &stderr, nil); err == nil {
		t.Fatal("expected error when email argument is missing")
	}
}
