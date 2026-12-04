// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package apppassword

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	defaultStalwartBaseURL      = "http://stalwart:8080"
	defaultStalwartMetadataPath = "/data/stalwart-app-passwords.json"
)

// StalwartConfig configures a StalwartStore instance.
type StalwartConfig struct {
	BaseURL       string
	AdminUser     string
	AdminPassword string
	MetadataPath  string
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
		MetadataPath:  defaultStalwartMetadataPath,
	}
}

// StalwartStore implements Store using Stalwart's REST API (/api/principal/{email}).
type StalwartStore struct {
	BaseURL       string
	AdminUser     string
	AdminPassword string
	MetadataPath  string
	Client        *http.Client

	mu      sync.RWMutex
	loaded  bool
	records map[string]AppPassword
}

type stalwartPrincipalResponse struct {
	Data *struct {
		Secrets []string `json:"secrets"`
	} `json:"data"`
	Secrets []string `json:"secrets"`
}

type stalwartPatchOp struct {
	Action string   `json:"action"`
	Field  string   `json:"field"`
	Value  []string `json:"value"`
}

type stalwartMetadata struct {
	Passwords []AppPassword `json:"passwords"`
}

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
	metadataPath := cfg.MetadataPath
	if metadataPath == "" {
		metadataPath = defaultStalwartMetadataPath
	}
	client := cfg.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	return &StalwartStore{
		BaseURL:       baseURL,
		AdminUser:     cfg.AdminUser,
		AdminPassword: cfg.AdminPassword,
		MetadataPath:  metadataPath,
		Client:        client,
		records:       make(map[string]AppPassword),
	}
}

func (s *StalwartStore) principalURL(email string) string {
	base := strings.TrimRight(s.BaseURL, "/")
	return fmt.Sprintf("%s/api/principal/%s", base, url.PathEscape(email))
}

func (s *StalwartStore) ensureLoadedLocked() {
	if s.records == nil {
		s.records = make(map[string]AppPassword)
	}
	if s.loaded {
		return
	}
	s.loaded = true

	if s.MetadataPath == "" {
		return
	}
	data, err := os.ReadFile(s.MetadataPath)
	if err != nil {
		return
	}
	var meta stalwartMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return
	}
	for _, pw := range meta.Passwords {
		if pw.ID != "" {
			s.records[pw.ID] = pw
		}
	}
}

func (s *StalwartStore) saveMetadataLocked() {
	if s.MetadataPath == "" {
		return
	}
	meta := stalwartMetadata{
		Passwords: make([]AppPassword, 0, len(s.records)),
	}
	for _, pw := range s.records {
		meta.Passwords = append(meta.Passwords, pw)
	}
	sort.Slice(meta.Passwords, func(i, j int) bool {
		if !meta.Passwords[i].CreatedAt.Equal(meta.Passwords[j].CreatedAt) {
			return meta.Passwords[i].CreatedAt.Before(meta.Passwords[j].CreatedAt)
		}
		return meta.Passwords[i].ID < meta.Passwords[j].ID
	})

	if err := writeJSONFile(s.MetadataPath, meta); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to write stalwart metadata: %v\n", err)
	}
}

func (s *StalwartStore) getPrincipalSecrets(email string) ([]string, bool, error) {
	req, err := http.NewRequest(http.MethodGet, s.principalURL(email), nil)
	if err != nil {
		return nil, false, fmt.Errorf("create request: %w", err)
	}
	req.SetBasicAuth(s.AdminUser, s.AdminPassword)

	resp, err := s.Client.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("http request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, false, fmt.Errorf("stalwart api error: %s (status %d)", string(body), resp.StatusCode)
	}

	var parsed stalwartPrincipalResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, false, fmt.Errorf("decode response: %w", err)
	}

	if parsed.Data != nil {
		return append([]string(nil), parsed.Data.Secrets...), true, nil
	}
	return append([]string(nil), parsed.Secrets...), true, nil
}

func (s *StalwartStore) patchPrincipalSecrets(email string, secrets []string) error {
	if secrets == nil {
		secrets = []string{}
	}
	ops := []stalwartPatchOp{
		{
			Action: "set",
			Field:  "secrets",
			Value:  secrets,
		},
	}
	body, err := json.Marshal(ops)
	if err != nil {
		return fmt.Errorf("marshal payload: %w", err)
	}

	req, err := http.NewRequest(http.MethodPatch, s.principalURL(email), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.SetBasicAuth(s.AdminUser, s.AdminPassword)
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.Client.Do(req)
	if err != nil {
		return fmt.Errorf("http request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("stalwart api error: %s (status %d)", string(respBody), resp.StatusCode)
	}

	return nil
}

func (s *StalwartStore) Create(email, deviceName, plainPassword string) (*AppPassword, error) {
	if s.AdminUser == "" || s.AdminPassword == "" {
		return nil, fmt.Errorf("STALWART_ADMIN_USER and STALWART_ADMIN_PASSWORD must be set")
	}

	hash, err := HashPassword(plainPassword)
	if err != nil {
		return nil, fmt.Errorf("hash password: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureLoadedLocked()

	secrets, found, err := s.getPrincipalSecrets(email)
	if err != nil {
		return nil, fmt.Errorf("get principal: %w", err)
	}
	if !found {
		return nil, fmt.Errorf("principal not found: %s", email)
	}

	if !slices.Contains(secrets, hash) {
		secrets = append(secrets, hash)
	}

	if err := s.patchPrincipalSecrets(email, secrets); err != nil {
		return nil, fmt.Errorf("update principal secrets: %w", err)
	}

	appPassword := &AppPassword{
		ID:             uuid.New().String(),
		Email:          email,
		DeviceName:     deviceName,
		HashedPassword: hash,
		CreatedAt:      time.Now(),
		LastUsedAt:     time.Time{},
	}

	s.records[appPassword.ID] = *appPassword
	s.saveMetadataLocked()

	return appPassword, nil
}

func (s *StalwartStore) List(email string) ([]AppPassword, error) {
	if s.AdminUser == "" || s.AdminPassword == "" {
		return nil, fmt.Errorf("STALWART_ADMIN_USER and STALWART_ADMIN_PASSWORD must be set")
	}

	secrets, found, err := s.getPrincipalSecrets(email)
	if err != nil {
		return nil, fmt.Errorf("get principal: %w", err)
	}
	if !found {
		return []AppPassword{}, nil
	}

	activeSecrets := make(map[string]struct{}, len(secrets))
	for _, sec := range secrets {
		activeSecrets[sec] = struct{}{}
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	if !s.loaded {
		s.mu.RUnlock()
		s.mu.Lock()
		s.ensureLoadedLocked()
		s.mu.Unlock()
		s.mu.RLock()
	}

	result := make([]AppPassword, 0)
	for _, pw := range s.records {
		if pw.Email != email {
			continue
		}
		if _, ok := activeSecrets[pw.HashedPassword]; ok {
			result = append(result, pw)
		}
	}

	sort.Slice(result, func(i, j int) bool {
		if !result[i].CreatedAt.Equal(result[j].CreatedAt) {
			return result[i].CreatedAt.Before(result[j].CreatedAt)
		}
		return result[i].ID < result[j].ID
	})

	return result, nil
}

func (s *StalwartStore) Revoke(id string) error {
	if s.AdminUser == "" || s.AdminPassword == "" {
		return fmt.Errorf("STALWART_ADMIN_USER and STALWART_ADMIN_PASSWORD must be set")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureLoadedLocked()

	record, ok := s.records[id]
	if !ok {
		return fmt.Errorf("app password not found: %s", id)
	}

	secrets, found, err := s.getPrincipalSecrets(record.Email)
	if err != nil {
		return fmt.Errorf("get principal: %w", err)
	}
	if !found {
		return fmt.Errorf("principal not found: %s", record.Email)
	}

	filtered := make([]string, 0, len(secrets))
	for _, sec := range secrets {
		if sec != record.HashedPassword {
			filtered = append(filtered, sec)
		}
	}

	if err := s.patchPrincipalSecrets(record.Email, filtered); err != nil {
		return fmt.Errorf("update principal secrets: %w", err)
	}

	delete(s.records, id)
	s.saveMetadataLocked()

	return nil
}

func (s *StalwartStore) Verify(email, plainPassword string) (bool, error) {
	passwords, err := s.List(email)
	if err != nil {
		return false, fmt.Errorf("list passwords: %w", err)
	}

	for _, pw := range passwords {
		if VerifyPassword(plainPassword, pw.HashedPassword) {
			return true, nil
		}
	}

	return false, nil
}
