// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package apppassword

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

const (
	defaultStalwartBaseURL = "http://stalwart:8080"

	// JMAP capabilities used for Stalwart's management objects.
	jmapCoreCapability     = "urn:ietf:params:jmap:core"
	stalwartJMAPCapability = "urn:stalwart:jmap"

	// stalwartIDSeparator joins the Stalwart object id and the account
	// address into one AppPassword.ID, so Revoke knows which account an id
	// belongs to without keeping any local state.
	stalwartIDSeparator = ":"
)

// StalwartConfig configures a StalwartStore instance.
type StalwartConfig struct {
	BaseURL       string
	AdminUser     string
	AdminPassword string
	Client        *http.Client
}

// LoadStalwartConfigFromEnv loads Stalwart configuration from environment variables.
func LoadStalwartConfigFromEnv() StalwartConfig {
	baseURL := os.Getenv("STALWART_BASE_URL")
	if baseURL == "" {
		baseURL = defaultStalwartBaseURL
	}

	return StalwartConfig{
		BaseURL:       baseURL,
		AdminUser:     os.Getenv("STALWART_ADMIN_USER"),
		AdminPassword: os.Getenv("STALWART_ADMIN_PASSWORD"),
	}
}

// StalwartStore keeps app passwords in Stalwart 1.x itself, as AppPassword
// objects managed over JMAP (x:AppPassword/get and /set).
//
// Stalwart generates each secret and returns it once, so new app passwords
// are made with Issue, not Create. The store acts on a user's account by
// signing in as the administrator in Stalwart's master-user form
// ("user@example.com%admin@example.com" with the administrator's password),
// which needs the administrator to hold Stalwart's impersonate permission.
// Nothing is kept on local disk: device names and creation times live in
// Stalwart, so app passwords made in Stalwart's own account manager are
// listed too.
type StalwartStore struct {
	BaseURL       string
	AdminUser     string
	AdminPassword string
	Client        *http.Client
}

// ErrServerIssuedSecret is returned by StalwartStore.Create: Stalwart
// generates app passwords itself and cannot take one chosen elsewhere.
var ErrServerIssuedSecret = errors.New("stalwart generates app passwords itself; use Issue instead of Create")

// errStalwartUnauthorized means Stalwart refused the sign-in.
var errStalwartUnauthorized = errors.New("stalwart refused the sign-in")

// NewStalwartStore creates a Stalwart backend store from environment variables.
func NewStalwartStore() *StalwartStore {
	return NewStalwartStoreWithConfig(LoadStalwartConfigFromEnv())
}

// NewStalwartStoreWithConfig creates a Stalwart backend store with explicit configuration.
func NewStalwartStoreWithConfig(cfg StalwartConfig) *StalwartStore {
	baseURL := cfg.BaseURL
	if baseURL == "" {
		baseURL = defaultStalwartBaseURL
	}
	client := cfg.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	return &StalwartStore{
		BaseURL:       baseURL,
		AdminUser:     cfg.AdminUser,
		AdminPassword: cfg.AdminPassword,
		Client:        client,
	}
}

// jmapSession is the part of the JMAP session resource this store needs.
type jmapSession struct {
	PrimaryAccounts map[string]string          `json:"primaryAccounts"`
	Accounts        map[string]json.RawMessage `json:"accounts"`
}

type jmapRequest struct {
	Using       []string `json:"using"`
	MethodCalls [][3]any `json:"methodCalls"`
}

type jmapResponse struct {
	MethodResponses [][3]json.RawMessage `json:"methodResponses"`
}

// jmapError is both a method-level error and a per-object SetError.
type jmapError struct {
	Type        string `json:"type"`
	Description string `json:"description"`
}

func (e jmapError) String() string {
	if e.Description != "" {
		return e.Type + ": " + e.Description
	}
	return e.Type
}

type stalwartAppPassword struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Secret      string `json:"secret"`
	CreatedAt   string `json:"createdAt"`
}

type stalwartAppPasswordGetResponse struct {
	List []stalwartAppPassword `json:"list"`
}

type stalwartAppPasswordSetResponse struct {
	Created      map[string]stalwartAppPassword `json:"created"`
	NotCreated   map[string]jmapError           `json:"notCreated"`
	Destroyed    []string                       `json:"destroyed"`
	NotDestroyed map[string]jmapError           `json:"notDestroyed"`
}

func (s *StalwartStore) requireAdmin() error {
	if s.AdminUser == "" || s.AdminPassword == "" {
		return fmt.Errorf("STALWART_ADMIN_USER and STALWART_ADMIN_PASSWORD must be set")
	}
	return nil
}

func (s *StalwartStore) baseURL() string {
	return strings.TrimRight(s.BaseURL, "/")
}

// adminLoginFor returns the sign-in name that lets the administrator act on
// email's account: the master-user form, or the administrator's own name
// when email is the administrator.
func (s *StalwartStore) adminLoginFor(email string) string {
	if strings.EqualFold(email, s.AdminUser) {
		return s.AdminUser
	}
	return email + "%" + s.AdminUser
}

// session fetches the JMAP session for user/password and returns the id of
// the account it belongs to.
func (s *StalwartStore) session(user, password string) (string, error) {
	req, err := http.NewRequest(http.MethodGet, s.baseURL()+"/jmap/session", nil)
	if err != nil {
		return "", fmt.Errorf("create request: %w", err)
	}
	req.SetBasicAuth(user, password)

	resp, err := s.Client.Do(req)
	if err != nil {
		return "", fmt.Errorf("http request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return "", errStalwartUnauthorized
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("stalwart session error: %s (status %d)", strings.TrimSpace(string(body)), resp.StatusCode)
	}

	var sess jmapSession
	if err := json.NewDecoder(resp.Body).Decode(&sess); err != nil {
		return "", fmt.Errorf("decode session: %w", err)
	}
	for _, capability := range []string{stalwartJMAPCapability, jmapCoreCapability} {
		if id := sess.PrimaryAccounts[capability]; id != "" {
			return id, nil
		}
	}
	if len(sess.Accounts) == 1 {
		for id := range sess.Accounts {
			return id, nil
		}
	}
	return "", fmt.Errorf("stalwart session has no primary account")
}

// accountFor signs in as the administrator acting on email's account and
// returns that account's JMAP id.
func (s *StalwartStore) accountFor(email string) (string, error) {
	if strings.Contains(email, "%") {
		return "", fmt.Errorf("stalwart account address %q contains %%, which its master-user sign-in cannot express", email)
	}
	accountID, err := s.session(s.adminLoginFor(email), s.AdminPassword)
	if errors.Is(err, errStalwartUnauthorized) {
		return "", fmt.Errorf("stalwart refused the administrator's sign-in for %s: check STALWART_ADMIN_USER and STALWART_ADMIN_PASSWORD, that the account exists, and that the administrator may impersonate accounts", email)
	}
	return accountID, err
}

// call runs one JMAP method as the administrator acting on email's account
// and decodes its arguments into out.
func (s *StalwartStore) call(email, method string, args map[string]any, out any) error {
	accountID, err := s.accountFor(email)
	if err != nil {
		return err
	}
	args["accountId"] = accountID

	payload, err := json.Marshal(jmapRequest{
		Using:       []string{jmapCoreCapability, stalwartJMAPCapability},
		MethodCalls: [][3]any{{method, args, "0"}},
	})
	if err != nil {
		return fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequest(http.MethodPost, s.baseURL()+"/jmap/", bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.SetBasicAuth(s.adminLoginFor(email), s.AdminPassword)
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.Client.Do(req)
	if err != nil {
		return fmt.Errorf("http request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("stalwart api error: %s (status %d)", strings.TrimSpace(string(body)), resp.StatusCode)
	}

	var parsed jmapResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	if len(parsed.MethodResponses) != 1 {
		return fmt.Errorf("stalwart returned %d method responses, want 1", len(parsed.MethodResponses))
	}

	var name string
	if err := json.Unmarshal(parsed.MethodResponses[0][0], &name); err != nil {
		return fmt.Errorf("decode method name: %w", err)
	}
	if name == "error" {
		var mErr jmapError
		_ = json.Unmarshal(parsed.MethodResponses[0][1], &mErr)
		return fmt.Errorf("stalwart %s failed: %s", method, mErr)
	}
	if name != method {
		return fmt.Errorf("stalwart answered %s with %s", method, name)
	}
	if err := json.Unmarshal(parsed.MethodResponses[0][1], out); err != nil {
		return fmt.Errorf("decode %s response: %w", method, err)
	}
	return nil
}

func joinStalwartID(objectID, email string) string {
	return objectID + stalwartIDSeparator + email
}

func splitStalwartID(id string) (objectID, email string, ok bool) {
	objectID, email, ok = strings.Cut(id, stalwartIDSeparator)
	if !ok || objectID == "" || !strings.Contains(email, "@") {
		return "", "", false
	}
	return objectID, email, true
}

func parseStalwartTime(value string) time.Time {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}
	}
	return t
}

// Create always fails with ErrServerIssuedSecret, because Stalwart makes the
// secret. Callers check for SecretIssuer and use Issue.
func (s *StalwartStore) Create(email, deviceName, plainPassword string) (*AppPassword, error) {
	if err := s.requireAdmin(); err != nil {
		return nil, err
	}
	return nil, ErrServerIssuedSecret
}

// Issue asks Stalwart for a new app password on email's account and returns
// it with the secret, which Stalwart shows only once.
func (s *StalwartStore) Issue(email, deviceName string) (*AppPassword, string, error) {
	if err := s.requireAdmin(); err != nil {
		return nil, "", err
	}

	var resp stalwartAppPasswordSetResponse
	err := s.call(email, "x:AppPassword/set", map[string]any{
		"create": map[string]any{
			"new": map[string]any{
				"description": deviceName,
				"permissions": map[string]any{"@type": "Inherit"},
			},
		},
	}, &resp)
	if err != nil {
		return nil, "", err
	}
	if setErr, failed := resp.NotCreated["new"]; failed {
		return nil, "", fmt.Errorf("stalwart did not create the app password: %s", setErr)
	}
	created, ok := resp.Created["new"]
	if !ok || created.ID == "" {
		return nil, "", fmt.Errorf("stalwart did not report the new app password")
	}
	if created.Secret == "" {
		// Without the secret the app password is useless, so take it back.
		_ = s.destroy(email, created.ID)
		return nil, "", fmt.Errorf("stalwart did not return the new app password's secret")
	}

	createdAt := parseStalwartTime(created.CreatedAt)
	if createdAt.IsZero() {
		createdAt = time.Now()
	}
	return &AppPassword{
		ID:         joinStalwartID(created.ID, email),
		Email:      email,
		DeviceName: deviceName,
		CreatedAt:  createdAt,
	}, created.Secret, nil
}

// List returns the app passwords on email's account, oldest first.
func (s *StalwartStore) List(email string) ([]AppPassword, error) {
	if err := s.requireAdmin(); err != nil {
		return nil, err
	}

	var resp stalwartAppPasswordGetResponse
	err := s.call(email, "x:AppPassword/get", map[string]any{
		"ids":        nil,
		"properties": []string{"id", "description", "createdAt"},
	}, &resp)
	if err != nil {
		return nil, err
	}

	result := make([]AppPassword, 0, len(resp.List))
	for _, pw := range resp.List {
		if pw.ID == "" {
			continue
		}
		result = append(result, AppPassword{
			ID:         joinStalwartID(pw.ID, email),
			Email:      email,
			DeviceName: pw.Description,
			CreatedAt:  parseStalwartTime(pw.CreatedAt),
		})
	}
	sort.Slice(result, func(i, j int) bool {
		if !result[i].CreatedAt.Equal(result[j].CreatedAt) {
			return result[i].CreatedAt.Before(result[j].CreatedAt)
		}
		return result[i].ID < result[j].ID
	})
	return result, nil
}

func (s *StalwartStore) destroy(email, objectID string) error {
	var resp stalwartAppPasswordSetResponse
	if err := s.call(email, "x:AppPassword/set", map[string]any{
		"destroy": []string{objectID},
	}, &resp); err != nil {
		return err
	}
	if setErr, failed := resp.NotDestroyed[objectID]; failed {
		if setErr.Type == "notFound" {
			return fmt.Errorf("app password not found: %s", objectID)
		}
		return fmt.Errorf("stalwart did not revoke the app password: %s", setErr)
	}
	for _, id := range resp.Destroyed {
		if id == objectID {
			return nil
		}
	}
	return fmt.Errorf("stalwart did not confirm revoking the app password")
}

// Revoke deletes the app password with the given id from Stalwart.
func (s *StalwartStore) Revoke(id string) error {
	if err := s.requireAdmin(); err != nil {
		return err
	}
	objectID, email, ok := splitStalwartID(id)
	if !ok {
		return fmt.Errorf("app password not found: %s", id)
	}
	return s.destroy(email, objectID)
}

// Verify reports whether Stalwart accepts plainPassword for email. Stalwart
// does not say which credential matched, so the account's own password
// verifies too.
func (s *StalwartStore) Verify(email, plainPassword string) (bool, error) {
	if _, err := s.session(email, plainPassword); err != nil {
		if errors.Is(err, errStalwartUnauthorized) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
