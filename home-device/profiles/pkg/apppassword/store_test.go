// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package apppassword

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type mockStalwartServer struct {
	mu          sync.Mutex
	principals  map[string][]string
	getCount    int
	patchCount  int
	lastPatchOp []stalwartPatchOp
}

func (m *mockStalwartServer) handler(t *testing.T) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "admin" || pass != "secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		if !strings.HasPrefix(r.URL.Path, "/api/principal/") {
			http.NotFound(w, r)
			return
		}
		email := strings.TrimPrefix(r.URL.Path, "/api/principal/")

		m.mu.Lock()
		defer m.mu.Unlock()

		secrets, exists := m.principals[email]
		if !exists {
			http.NotFound(w, r)
			return
		}

		switch r.Method {
		case http.MethodGet:
			m.getCount++
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"type":    "individual",
					"name":    email,
					"secrets": secrets,
				},
			})
		case http.MethodPatch:
			m.patchCount++
			var ops []stalwartPatchOp
			if err := json.NewDecoder(r.Body).Decode(&ops); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			m.lastPatchOp = ops
			for _, op := range ops {
				if op.Action == "set" && op.Field == "secrets" {
					m.principals[email] = append([]string(nil), op.Value...)
				}
			}
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newTestClient(h http.Handler) *http.Client {
	return &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			return rec.Result(), nil
		}),
	}
}

func TestStalwartStoreLifecycle(t *testing.T) {
	primarySecret := "$2a$12$existingprimarysecrethash"
	mock := &mockStalwartServer{
		principals: map[string][]string{
			"alice@example.com": {primarySecret},
		},
	}
	client := newTestClient(mock.handler(t))

	metaPath := filepath.Join(t.TempDir(), "stalwart-app-passwords.json")
	store := &StalwartStore{
		BaseURL:       "http://stalwart.test",
		AdminUser:     "admin",
		AdminPassword: "secret",
		MetadataPath:  metaPath,
		Client:        client,
	}

	plain, err := GenerateAppPassword()
	if err != nil {
		t.Fatalf("GenerateAppPassword: %v", err)
	}

	created, err := store.Create("alice@example.com", "iPhone 15", plain)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if created.ID == "" {
		t.Fatal("expected non-empty deterministic ID")
	}
	if created.ID != deterministicSecretID("alice@example.com", created.HashedPassword) {
		t.Fatalf("expected deterministic ID, got %q", created.ID)
	}
	if strings.HasPrefix(created.HashedPassword, "$app$") {
		t.Fatalf("unexpected $app$ prefix in hash: %s", created.HashedPassword)
	}
	if !VerifyPassword(plain, created.HashedPassword) {
		t.Fatal("created HashedPassword does not verify against plain password")
	}

	// Verify Stalwart received GET + PATCH with preserved primary secret and raw bcrypt hash.
	mock.mu.Lock()
	secrets := append([]string(nil), mock.principals["alice@example.com"]...)
	patchOps := append([]stalwartPatchOp(nil), mock.lastPatchOp...)
	mock.mu.Unlock()

	if len(secrets) != 2 || secrets[0] != primarySecret || secrets[1] != created.HashedPassword {
		t.Fatalf("unexpected principal secrets after Create: %#v", secrets)
	}
	if len(patchOps) != 1 || patchOps[0].Action != "set" || patchOps[0].Field != "secrets" {
		t.Fatalf("unexpected PATCH payload: %#v", patchOps)
	}

	// List using a fresh store instance backed by the same MetadataPath.
	reloaded := &StalwartStore{
		BaseURL:       "http://stalwart.test",
		AdminUser:     "admin",
		AdminPassword: "secret",
		MetadataPath:  metaPath,
		Client:        client,
	}
	listed, err := reloaded.List("alice@example.com")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("expected 1 listed app password, got %d", len(listed))
	}
	if listed[0].ID != created.ID || listed[0].DeviceName != "iPhone 15" {
		t.Fatalf("unexpected listed entry: %+v", listed[0])
	}

	// Verify works for valid and invalid passwords.
	ok, err := reloaded.Verify("alice@example.com", plain)
	if err != nil || !ok {
		t.Fatalf("Verify valid password = (%v, %v), want (true, nil)", ok, err)
	}
	ok, err = reloaded.Verify("alice@example.com", "WRONG-PASS-WORD-1234")
	if err != nil || ok {
		t.Fatalf("Verify invalid password = (%v, %v), want (false, nil)", ok, err)
	}

	// Revoke removes the app password from Stalwart secrets while keeping primarySecret.
	if err := reloaded.Revoke(created.ID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	mock.mu.Lock()
	secretsAfter := append([]string(nil), mock.principals["alice@example.com"]...)
	mock.mu.Unlock()
	if len(secretsAfter) != 1 || secretsAfter[0] != primarySecret {
		t.Fatalf("expected only primarySecret after Revoke, got %#v", secretsAfter)
	}

	listedAfter, err := reloaded.List("alice@example.com")
	if err != nil {
		t.Fatalf("List after Revoke: %v", err)
	}
	if len(listedAfter) != 0 {
		t.Fatalf("expected 0 app passwords after Revoke, got %d", len(listedAfter))
	}

	if err := reloaded.Revoke(created.ID); err == nil {
		t.Fatal("expected error revoking already-revoked ID")
	}
}

func TestStalwartStoreRequiresCredentials(t *testing.T) {
	store := &StalwartStore{BaseURL: "http://127.0.0.1:1"}
	if _, err := store.Create("alice@example.com", "Mac", "AAAA-BBBB-CCCC-DDDD"); err == nil {
		t.Fatal("expected error when credentials are missing")
	}
	if _, err := store.List("alice@example.com"); err == nil {
		t.Fatal("expected error when credentials are missing")
	}
	if err := store.Revoke("some-id"); err == nil {
		t.Fatal("expected error when credentials are missing")
	}
}

func TestDovecotStorePasswdFileSync(t *testing.T) {
	dir := t.TempDir()
	store := NewDovecotStore(filepath.Join(dir, "app-passwords.json"))

	plain1, err := GenerateAppPassword()
	if err != nil {
		t.Fatalf("GenerateAppPassword: %v", err)
	}
	ap1, err := store.Create("alice@example.com", "iPhone", plain1)
	if err != nil {
		t.Fatalf("Create 1: %v", err)
	}

	plain2, err := GenerateAppPassword()
	if err != nil {
		t.Fatalf("GenerateAppPassword: %v", err)
	}
	ap2, err := store.Create("bob@example.org", "Thunderbird", plain2)
	if err != nil {
		t.Fatalf("Create 2: %v", err)
	}

	passwdPath := filepath.Join(dir, "dovecot-app-passwords")
	data, err := os.ReadFile(passwdPath)
	if err != nil {
		t.Fatalf("read dovecot-app-passwords: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, "alice@example.com:{BLF-CRYPT}"+ap1.HashedPassword+"\n") {
		t.Fatalf("missing alice entry in dovecot-app-passwords: %q", content)
	}
	if !strings.Contains(content, "bob@example.org:{BLF-CRYPT}"+ap2.HashedPassword+"\n") {
		t.Fatalf("missing bob entry in dovecot-app-passwords: %q", content)
	}

	ok, err := store.Verify("alice@example.com", plain1)
	if err != nil || !ok {
		t.Fatalf("Verify = (%v, %v), want (true, nil)", ok, err)
	}

	if err := store.Revoke(ap1.ID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	dataAfter, err := os.ReadFile(passwdPath)
	if err != nil {
		t.Fatalf("read dovecot-app-passwords after revoke: %v", err)
	}
	after := string(dataAfter)
	if strings.Contains(after, "alice@example.com") {
		t.Fatalf("revoked alice entry still present in dovecot-app-passwords: %q", after)
	}
	if !strings.Contains(after, "bob@example.org:{BLF-CRYPT}"+ap2.HashedPassword+"\n") {
		t.Fatalf("bob entry unexpectedly removed from dovecot-app-passwords: %q", after)
	}
}

func TestMaddyStorePasswdFileSync(t *testing.T) {
	dir := t.TempDir()
	store := NewMaddyStore(filepath.Join(dir, "app-passwords.json"))

	plain1, err := GenerateAppPassword()
	if err != nil {
		t.Fatalf("GenerateAppPassword: %v", err)
	}
	ap1, err := store.Create("alice@example.com", "iPhone", plain1)
	if err != nil {
		t.Fatalf("Create 1: %v", err)
	}

	plain2, err := GenerateAppPassword()
	if err != nil {
		t.Fatalf("GenerateAppPassword: %v", err)
	}
	ap2, err := store.Create("bob@example.org", "Mail.app", plain2)
	if err != nil {
		t.Fatalf("Create 2: %v", err)
	}

	passwdPath := filepath.Join(dir, "maddy-app-passwords")
	data, err := os.ReadFile(passwdPath)
	if err != nil {
		t.Fatalf("read maddy-app-passwords: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, "alice@example.com:{BCRYPT}"+ap1.HashedPassword+"\n") {
		t.Fatalf("missing alice entry in maddy-app-passwords: %q", content)
	}
	if !strings.Contains(content, "bob@example.org:{BCRYPT}"+ap2.HashedPassword+"\n") {
		t.Fatalf("missing bob entry in maddy-app-passwords: %q", content)
	}

	ok, err := store.Verify("bob@example.org", plain2)
	if err != nil || !ok {
		t.Fatalf("Verify = (%v, %v), want (true, nil)", ok, err)
	}

	if err := store.Revoke(ap1.ID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	dataAfter, err := os.ReadFile(passwdPath)
	if err != nil {
		t.Fatalf("read maddy-app-passwords after revoke: %v", err)
	}
	after := string(dataAfter)
	if strings.Contains(after, "alice@example.com") {
		t.Fatalf("revoked alice entry still present in maddy-app-passwords: %q", after)
	}
	if !strings.Contains(after, "bob@example.org:{BCRYPT}"+ap2.HashedPassword+"\n") {
		t.Fatalf("bob entry unexpectedly removed from maddy-app-passwords: %q", after)
	}
}
