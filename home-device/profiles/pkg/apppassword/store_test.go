// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package apppassword

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// mockStalwartServer stands in for Stalwart 1.x: a JMAP session endpoint
// and x:AppPassword/get and /set, with master-user sign-in
// ("user%admin" plus the admin's password).
type mockStalwartServer struct {
	mu         sync.Mutex
	adminUser  string
	adminPass  string
	accounts   map[string]*mockStalwartAccount // by email
	nextID     int
	maxPerUser int
	calls      []string
}

type mockStalwartAccount struct {
	id           string
	password     string
	appPasswords map[string]mockStalwartAppPassword
}

type mockStalwartAppPassword struct {
	description string
	secret      string
	createdAt   time.Time
}

func newMockStalwartServer(emails ...string) *mockStalwartServer {
	m := &mockStalwartServer{
		adminUser: "admin@example.com",
		adminPass: "secret",
		accounts:  map[string]*mockStalwartAccount{},
	}
	for i, email := range append([]string{"admin@example.com"}, emails...) {
		m.accounts[email] = &mockStalwartAccount{
			id:           fmt.Sprintf("acct%d", i),
			password:     "account-password",
			appPasswords: map[string]mockStalwartAppPassword{},
		}
	}
	m.accounts["admin@example.com"].password = m.adminPass
	return m
}

// authenticate returns the email of the account the request acts on.
func (m *mockStalwartServer) authenticate(r *http.Request) (string, bool) {
	user, pass, ok := r.BasicAuth()
	if !ok {
		return "", false
	}
	if target, impersonator, found := strings.Cut(user, "%"); found {
		if impersonator != m.adminUser || pass != m.adminPass {
			return "", false
		}
		_, exists := m.accounts[target]
		return target, exists
	}
	acct, exists := m.accounts[user]
	if !exists {
		return "", false
	}
	if pass == acct.password {
		return user, true
	}
	for _, ap := range acct.appPasswords {
		if pass == ap.secret {
			return user, true
		}
	}
	return "", false
}

func (m *mockStalwartServer) handler(t *testing.T) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()

		email, ok := m.authenticate(r)
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		acct := m.accounts[email]

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/jmap/session":
			m.calls = append(m.calls, "session")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"accounts":        map[string]any{acct.id: map[string]any{"name": email}},
				"primaryAccounts": map[string]string{"urn:stalwart:jmap": acct.id},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/jmap/":
			var req struct {
				Using       []string `json:"using"`
				MethodCalls [][3]json.RawMessage
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if !slices.Contains(req.Using, "urn:stalwart:jmap") || len(req.MethodCalls) != 1 {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			var method string
			_ = json.Unmarshal(req.MethodCalls[0][0], &method)
			var args map[string]json.RawMessage
			_ = json.Unmarshal(req.MethodCalls[0][1], &args)
			m.calls = append(m.calls, method)

			var accountID string
			_ = json.Unmarshal(args["accountId"], &accountID)
			var result any
			if accountID != acct.id {
				method, result = "error", map[string]string{"type": "forbidden"}
			} else {
				result = m.handleMethod(method, args, acct)
				if errResult, isErr := result.(mockMethodError); isErr {
					method, result = "error", map[string]string{"type": string(errResult)}
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"methodResponses": []any{[]any{method, result, "0"}},
			})
		default:
			http.NotFound(w, r)
		}
	})
}

type mockMethodError string

func (m *mockStalwartServer) handleMethod(method string, args map[string]json.RawMessage, acct *mockStalwartAccount) any {
	switch method {
	case "x:AppPassword/get":
		list := []map[string]any{}
		for id, ap := range acct.appPasswords {
			list = append(list, map[string]any{
				"id":          id,
				"description": ap.description,
				"createdAt":   ap.createdAt.UTC().Format(time.RFC3339),
			})
		}
		return map[string]any{"accountId": acct.id, "list": list, "notFound": []string{}}
	case "x:AppPassword/set":
		created := map[string]any{}
		notCreated := map[string]any{}
		destroyed := []string{}
		notDestroyed := map[string]any{}

		var create map[string]map[string]json.RawMessage
		_ = json.Unmarshal(args["create"], &create)
		for key, obj := range create {
			var description string
			_ = json.Unmarshal(obj["description"], &description)
			if description == "" {
				notCreated[key] = map[string]string{"type": "invalidProperties"}
				continue
			}
			if m.maxPerUser > 0 && len(acct.appPasswords) >= m.maxPerUser {
				notCreated[key] = map[string]string{"type": "overQuota", "description": "too many app passwords"}
				continue
			}
			m.nextID++
			id := fmt.Sprintf("ap%d", m.nextID)
			secret := fmt.Sprintf("app_secret%d", m.nextID)
			createdAt := time.Date(2026, 12, 9, 12, 0, m.nextID, 0, time.UTC)
			acct.appPasswords[id] = mockStalwartAppPassword{description: description, secret: secret, createdAt: createdAt}
			created[key] = map[string]any{"id": id, "secret": secret, "createdAt": createdAt.Format(time.RFC3339)}
		}

		var destroy []string
		_ = json.Unmarshal(args["destroy"], &destroy)
		for _, id := range destroy {
			if _, ok := acct.appPasswords[id]; !ok {
				notDestroyed[id] = map[string]string{"type": "notFound"}
				continue
			}
			delete(acct.appPasswords, id)
			destroyed = append(destroyed, id)
		}
		return map[string]any{
			"accountId": acct.id, "created": created, "notCreated": notCreated,
			"destroyed": destroyed, "notDestroyed": notDestroyed,
		}
	default:
		return mockMethodError("unknownMethod")
	}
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

func newMockStalwartStore(t *testing.T, mock *mockStalwartServer) *StalwartStore {
	t.Helper()
	return NewStalwartStoreWithConfig(StalwartConfig{
		BaseURL:       "http://stalwart.test",
		AdminUser:     mock.adminUser,
		AdminPassword: mock.adminPass,
		Client:        newTestClient(mock.handler(t)),
	})
}

// createForTest makes an app password the way the store expects: through
// Issue when the mail server generates the secret, else through Create.
func createForTest(t *testing.T, store Store, email, deviceName string) (*AppPassword, string) {
	t.Helper()
	if issuer, ok := store.(SecretIssuer); ok {
		ap, secret, err := issuer.Issue(email, deviceName)
		if err != nil {
			t.Fatalf("Issue(%s): %v", email, err)
		}
		return ap, secret
	}
	plain, err := GenerateAppPassword()
	if err != nil {
		t.Fatalf("GenerateAppPassword: %v", err)
	}
	ap, err := store.Create(email, deviceName, plain)
	if err != nil {
		t.Fatalf("Create(%s): %v", email, err)
	}
	return ap, plain
}

func TestStalwartStoreLifecycle(t *testing.T) {
	mock := newMockStalwartServer("alice@example.com")
	store := newMockStalwartStore(t, mock)

	if _, err := store.Create("alice@example.com", "iPhone 15", "AAAA-BBBB-CCCC-DDDD"); !errors.Is(err, ErrServerIssuedSecret) {
		t.Fatalf("Create err = %v, want ErrServerIssuedSecret", err)
	}

	created, secret, err := store.Issue("alice@example.com", "iPhone 15")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if secret == "" || created.HashedPassword != "" {
		t.Fatalf("Issue returned secret %q and hash %q, want a secret and no hash", secret, created.HashedPassword)
	}
	if created.Email != "alice@example.com" || created.DeviceName != "iPhone 15" || created.CreatedAt.IsZero() {
		t.Fatalf("unexpected created record: %+v", created)
	}

	// The app password lives in Stalwart on Alice's account, made through
	// the administrator's master-user sign-in.
	mock.mu.Lock()
	stored := mock.accounts["alice@example.com"].appPasswords
	adminStored := len(mock.accounts["admin@example.com"].appPasswords)
	mock.mu.Unlock()
	if len(stored) != 1 || adminStored != 0 {
		t.Fatalf("app passwords: alice %d, admin %d; want 1 and 0", len(stored), adminStored)
	}

	// A fresh store lists it from Stalwart; nothing is kept locally.
	reloaded := newMockStalwartStore(t, mock)
	listed, err := reloaded.List("alice@example.com")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != created.ID || listed[0].DeviceName != "iPhone 15" {
		t.Fatalf("unexpected list: %+v", listed)
	}

	ok, err := reloaded.Verify("alice@example.com", secret)
	if err != nil || !ok {
		t.Fatalf("Verify valid secret = (%v, %v), want (true, nil)", ok, err)
	}
	ok, err = reloaded.Verify("alice@example.com", "app_wrong")
	if err != nil || ok {
		t.Fatalf("Verify wrong secret = (%v, %v), want (false, nil)", ok, err)
	}

	if err := reloaded.Revoke(created.ID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	listedAfter, err := reloaded.List("alice@example.com")
	if err != nil {
		t.Fatalf("List after Revoke: %v", err)
	}
	if len(listedAfter) != 0 {
		t.Fatalf("expected 0 app passwords after Revoke, got %d", len(listedAfter))
	}
	ok, err = reloaded.Verify("alice@example.com", secret)
	if err != nil || ok {
		t.Fatalf("Verify revoked secret = (%v, %v), want (false, nil)", ok, err)
	}

	if err := reloaded.Revoke(created.ID); err == nil {
		t.Fatal("expected error revoking already-revoked ID")
	}
	if err := reloaded.Revoke("no-separator"); err == nil {
		t.Fatal("expected error revoking a malformed ID")
	}
}

func TestStalwartStoreAdminOwnAccountUsesPlainSignIn(t *testing.T) {
	mock := newMockStalwartServer()
	store := newMockStalwartStore(t, mock)

	if _, _, err := store.Issue("admin@example.com", "Laptop"); err != nil {
		t.Fatalf("Issue for the administrator: %v", err)
	}
	mock.mu.Lock()
	n := len(mock.accounts["admin@example.com"].appPasswords)
	mock.mu.Unlock()
	if n != 1 {
		t.Fatalf("admin app passwords = %d, want 1", n)
	}
}

func TestStalwartStoreReportsServerRefusals(t *testing.T) {
	mock := newMockStalwartServer("alice@example.com")
	mock.maxPerUser = 1
	store := newMockStalwartStore(t, mock)

	if _, _, err := store.Issue("alice@example.com", "Phone"); err != nil {
		t.Fatalf("first Issue: %v", err)
	}
	if _, _, err := store.Issue("alice@example.com", "Tablet"); err == nil || !strings.Contains(err.Error(), "overQuota") {
		t.Fatalf("second Issue err = %v, want overQuota", err)
	}

	if _, err := store.List("nobody@example.com"); err == nil || !strings.Contains(err.Error(), "refused the administrator's sign-in") {
		t.Fatalf("List unknown account err = %v, want a refused sign-in", err)
	}

	wrongAdmin := newMockStalwartStore(t, mock)
	wrongAdmin.AdminPassword = "wrong"
	if _, err := wrongAdmin.List("alice@example.com"); err == nil {
		t.Fatal("expected error with a wrong administrator password")
	}

	if _, err := store.List("odd%name@example.com"); err == nil {
		t.Fatal("expected error for an address containing %")
	}
}

func TestStalwartStoreRequiresCredentials(t *testing.T) {
	store := &StalwartStore{BaseURL: "http://127.0.0.1:1"}
	if _, err := store.Create("alice@example.com", "Mac", "AAAA-BBBB-CCCC-DDDD"); err == nil {
		t.Fatal("expected error when credentials are missing")
	}
	if _, _, err := store.Issue("alice@example.com", "Mac"); err == nil {
		t.Fatal("expected error when credentials are missing")
	}
	if _, err := store.List("alice@example.com"); err == nil {
		t.Fatal("expected error when credentials are missing")
	}
	if err := store.Revoke("ap1:alice@example.com"); err == nil {
		t.Fatal("expected error when credentials are missing")
	}
}

func TestDovecotStorePasswdFileSync(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(Config{
		Backend:   "dovecot",
		StorePath: filepath.Join(dir, "app-passwords.json"),
	})
	if err != nil {
		t.Fatalf("Open dovecot: %v", err)
	}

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
	store, err := Open(Config{
		Backend:   "maddy",
		StorePath: filepath.Join(dir, "app-passwords.json"),
	})
	if err != nil {
		t.Fatalf("Open maddy: %v", err)
	}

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
	if !strings.Contains(content, "alice@example.com:bcrypt:"+ap1.HashedPassword+"\n") {
		t.Fatalf("missing alice entry in maddy-app-passwords: %q", content)
	}
	if !strings.Contains(content, "bob@example.org:bcrypt:"+ap2.HashedPassword+"\n") {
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
	if !strings.Contains(after, "bob@example.org:bcrypt:"+ap2.HashedPassword+"\n") {
		t.Fatalf("bob entry unexpectedly removed from maddy-app-passwords: %q", after)
	}
}

func TestOpenUnknownBackend(t *testing.T) {
	if _, err := Open(Config{Backend: "unknown"}); err == nil {
		t.Fatal("expected error for unknown backend")
	}
}

func TestNewStalwartStoreWithConfigIgnoresEnv(t *testing.T) {
	t.Setenv("STALWART_BASE_URL", "http://env.example.test")
	t.Setenv("STALWART_ADMIN_USER", "env-user")
	t.Setenv("STALWART_ADMIN_PASSWORD", "env-pass")

	store := NewStalwartStoreWithConfig(StalwartConfig{
		BaseURL:       "http://explicit.example.test",
		AdminUser:     "explicit-user",
		AdminPassword: "explicit-pass",
	})

	if store.BaseURL != "http://explicit.example.test" {
		t.Fatalf("BaseURL = %q, want explicit URL", store.BaseURL)
	}
	if store.AdminUser != "explicit-user" || store.AdminPassword != "explicit-pass" {
		t.Fatalf("unexpected credentials: %q / %q", store.AdminUser, store.AdminPassword)
	}

	emptyStore := NewStalwartStoreWithConfig(StalwartConfig{})
	if emptyStore.AdminUser != "" || emptyStore.AdminPassword != "" {
		t.Fatalf("expected empty credentials when not passed in StalwartConfig, got %q / %q", emptyStore.AdminUser, emptyStore.AdminPassword)
	}
}

func TestStoreContract(t *testing.T) {
	backends := []struct {
		name      string
		openStore func(t *testing.T) func() (Store, error)
	}{
		{
			name: "dovecot",
			openStore: func(t *testing.T) func() (Store, error) {
				storePath := filepath.Join(t.TempDir(), "app-passwords.json")
				return func() (Store, error) {
					return Open(Config{Backend: "dovecot", StorePath: storePath})
				}
			},
		},
		{
			name: "postfix-dovecot",
			openStore: func(t *testing.T) func() (Store, error) {
				storePath := filepath.Join(t.TempDir(), "app-passwords.json")
				return func() (Store, error) {
					return Open(Config{Backend: "postfix-dovecot", StorePath: storePath})
				}
			},
		},
		{
			name: "maddy",
			openStore: func(t *testing.T) func() (Store, error) {
				storePath := filepath.Join(t.TempDir(), "app-passwords.json")
				return func() (Store, error) {
					return Open(Config{Backend: "maddy", StorePath: storePath})
				}
			},
		},
		{
			name: "stalwart",
			openStore: func(t *testing.T) func() (Store, error) {
				mock := newMockStalwartServer("alice@example.com", "bob@example.com")
				client := newTestClient(mock.handler(t))
				return func() (Store, error) {
					return Open(Config{
						Backend: "stalwart",
						Stalwart: StalwartConfig{
							BaseURL:       "http://stalwart.test",
							AdminUser:     mock.adminUser,
							AdminPassword: mock.adminPass,
							Client:        client,
						},
					})
				}
			},
		},
	}

	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			reopen := b.openStore(t)
			store, err := reopen()
			if err != nil {
				t.Fatalf("Open: %v", err)
			}

			// Empty list initially.
			initial, err := store.List("alice@example.com")
			if err != nil {
				t.Fatalf("List initial: %v", err)
			}
			if len(initial) != 0 {
				t.Fatalf("expected 0 initial passwords, got %d", len(initial))
			}

			apA, plainA := createForTest(t, store, "alice@example.com", "Phone")
			if apA.ID == "" || apA.Email != "alice@example.com" || apA.DeviceName != "Phone" {
				t.Fatalf("unexpected created record A: %+v", apA)
			}

			apB, plainB := createForTest(t, store, "bob@example.com", "Laptop")

			// List isolates by email.
			aliceList, err := store.List("alice@example.com")
			if err != nil {
				t.Fatalf("List alice: %v", err)
			}
			if len(aliceList) != 1 || aliceList[0].ID != apA.ID {
				t.Fatalf("unexpected alice list: %+v", aliceList)
			}

			// Verify valid, invalid, and cross-user passwords.
			ok, err := store.Verify("alice@example.com", plainA)
			if err != nil || !ok {
				t.Fatalf("Verify alice valid = (%v, %v), want (true, nil)", ok, err)
			}
			ok, err = store.Verify("alice@example.com", plainB)
			if err != nil || ok {
				t.Fatalf("Verify alice with bob's password = (%v, %v), want (false, nil)", ok, err)
			}
			ok, err = store.Verify("unknown@example.com", plainA)
			if err != nil || ok {
				t.Fatalf("Verify unknown user = (%v, %v), want (false, nil)", ok, err)
			}

			// Reopen from disk and verify persistence.
			reopened, err := reopen()
			if err != nil {
				t.Fatalf("reopen: %v", err)
			}
			bobList, err := reopened.List("bob@example.com")
			if err != nil {
				t.Fatalf("List bob after reopen: %v", err)
			}
			if len(bobList) != 1 || bobList[0].ID != apB.ID {
				t.Fatalf("unexpected bob list after reopen: %+v", bobList)
			}

			// Revoke A; B remains valid.
			if err := reopened.Revoke(apA.ID); err != nil {
				t.Fatalf("Revoke A: %v", err)
			}
			ok, err = reopened.Verify("alice@example.com", plainA)
			if err != nil || ok {
				t.Fatalf("Verify revoked alice = (%v, %v), want (false, nil)", ok, err)
			}
			ok, err = reopened.Verify("bob@example.com", plainB)
			if err != nil || !ok {
				t.Fatalf("Verify bob after revoking alice = (%v, %v), want (true, nil)", ok, err)
			}

			// Revoking non-existent or already-revoked ID fails.
			if err := reopened.Revoke(apA.ID); err == nil {
				t.Fatal("expected error revoking already-revoked ID")
			}
			if err := reopened.Revoke("nonexistent-id"); err == nil {
				t.Fatal("expected error revoking nonexistent ID")
			}
		})
	}
}

func TestFileStoreConcurrentCreateVerifyRevoke(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(Config{
		Backend:   "dovecot",
		StorePath: filepath.Join(dir, "app-passwords.json"),
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	const workers = 6
	type item struct {
		email string
		plain string
		id    string
	}

	results := make(chan item, workers)
	errs := make(chan error, workers*3)

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			email := fmt.Sprintf("user%d@example.com", idx)
			plain, err := GenerateAppPassword()
			if err != nil {
				errs <- err
				return
			}
			ap, err := store.Create(email, fmt.Sprintf("Device-%d", idx), plain)
			if err != nil {
				errs <- err
				return
			}
			ok, err := store.Verify(email, plain)
			if err != nil {
				errs <- err
				return
			}
			if !ok {
				errs <- fmt.Errorf("verify failed for %s", email)
				return
			}
			results <- item{email: email, plain: plain, id: ap.ID}
		}(i)
	}
	wg.Wait()
	close(results)
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent Create/Verify error: %v", err)
	}

	var created []item
	for it := range results {
		created = append(created, it)
	}
	if len(created) != workers {
		t.Fatalf("created %d items, want %d", len(created), workers)
	}

	// Concurrently verify half and revoke the other half.
	var wg2 sync.WaitGroup
	errs2 := make(chan error, workers)
	for i, it := range created {
		wg2.Add(1)
		go func(idx int, entry item) {
			defer wg2.Done()
			if idx%2 == 0 {
				if err := store.Revoke(entry.id); err != nil {
					errs2 <- err
				}
			} else {
				ok, err := store.Verify(entry.email, entry.plain)
				if err != nil {
					errs2 <- err
					return
				}
				if !ok {
					errs2 <- fmt.Errorf("expected verify to succeed for %s", entry.email)
				}
			}
		}(i, it)
	}
	wg2.Wait()
	close(errs2)

	for err := range errs2 {
		t.Fatalf("concurrent Verify/Revoke error: %v", err)
	}

	// Verify final state is consistent and JSON + passwd files are valid.
	for i, it := range created {
		list, err := store.List(it.email)
		if err != nil {
			t.Fatalf("List %s: %v", it.email, err)
		}
		if i%2 == 0 {
			if len(list) != 0 {
				t.Fatalf("expected 0 entries for revoked %s, got %d", it.email, len(list))
			}
		} else {
			if len(list) != 1 || list[0].LastUsedAt.IsZero() {
				t.Fatalf("expected 1 entry with LastUsedAt set for %s, got %+v", it.email, list)
			}
		}
	}

	passwdData, err := os.ReadFile(filepath.Join(dir, "dovecot-app-passwords"))
	if err != nil {
		t.Fatalf("read dovecot-app-passwords: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(passwdData)), "\n")
	if len(lines) != workers/2 {
		t.Fatalf("expected %d lines in dovecot-app-passwords, got %d (%q)", workers/2, len(lines), string(passwdData))
	}
}
