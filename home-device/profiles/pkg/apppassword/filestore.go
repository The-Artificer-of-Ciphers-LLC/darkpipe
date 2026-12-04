// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 The Artificer of Ciphers, LLC

package apppassword

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
)

const defaultFileStorePath = "/data/app-passwords.json"

type fileStorage struct {
	Passwords []AppPassword `json:"passwords"`
}

// fileStore implements Store using an atomic JSON file and a synced passwd-file.
type fileStore struct {
	filePath       string
	passwdFilePath string
	hashPrefix     string
	mu             sync.RWMutex
}

func newFileStore(filePath, passwdFileName, hashPrefix string) *fileStore {
	if filePath == "" {
		filePath = defaultFileStorePath
	}
	return &fileStore{
		filePath:       filePath,
		passwdFilePath: filepath.Join(filepath.Dir(filePath), passwdFileName),
		hashPrefix:     hashPrefix,
	}
}

func (f *fileStore) loadLocked() (*fileStorage, error) {
	data, err := os.ReadFile(f.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return &fileStorage{Passwords: []AppPassword{}}, nil
		}
		return nil, fmt.Errorf("read file: %w", err)
	}

	var storage fileStorage
	if err := json.Unmarshal(data, &storage); err != nil {
		return nil, fmt.Errorf("decode json: %w", err)
	}
	return &storage, nil
}

func (f *fileStore) saveAndSyncLocked(storage *fileStorage) error {
	if err := writeJSONFile(f.filePath, storage); err != nil {
		return fmt.Errorf("save storage: %w", err)
	}
	if err := writePasswdFile(f.passwdFilePath, f.hashPrefix, storage.Passwords); err != nil {
		return fmt.Errorf("sync passwd-file: %w", err)
	}
	return nil
}

func (f *fileStore) Create(email, deviceName, plainPassword string) (*AppPassword, error) {
	hash, err := HashPassword(plainPassword)
	if err != nil {
		return nil, fmt.Errorf("hash password: %w", err)
	}

	appPassword := &AppPassword{
		ID:             uuid.New().String(),
		Email:          email,
		DeviceName:     deviceName,
		HashedPassword: hash,
		CreatedAt:      time.Now(),
		LastUsedAt:     time.Time{},
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	storage, err := f.loadLocked()
	if err != nil {
		return nil, fmt.Errorf("load storage: %w", err)
	}

	storage.Passwords = append(storage.Passwords, *appPassword)
	if err := f.saveAndSyncLocked(storage); err != nil {
		return nil, err
	}

	return appPassword, nil
}

func (f *fileStore) List(email string) ([]AppPassword, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()

	storage, err := f.loadLocked()
	if err != nil {
		return nil, fmt.Errorf("load storage: %w", err)
	}

	var result []AppPassword
	for _, pw := range storage.Passwords {
		if pw.Email == email {
			result = append(result, pw)
		}
	}

	return result, nil
}

func (f *fileStore) Revoke(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	storage, err := f.loadLocked()
	if err != nil {
		return fmt.Errorf("load storage: %w", err)
	}

	filtered := make([]AppPassword, 0, len(storage.Passwords))
	found := false
	for _, pw := range storage.Passwords {
		if pw.ID != id {
			filtered = append(filtered, pw)
		} else {
			found = true
		}
	}

	if !found {
		return fmt.Errorf("app password not found: %s", id)
	}

	storage.Passwords = filtered
	return f.saveAndSyncLocked(storage)
}

func (f *fileStore) Verify(email, plainPassword string) (bool, error) {
	f.mu.RLock()
	storage, err := f.loadLocked()
	f.mu.RUnlock()
	if err != nil {
		return false, fmt.Errorf("load storage: %w", err)
	}

	var matchedID string
	for _, pw := range storage.Passwords {
		if pw.Email == email && VerifyPassword(plainPassword, pw.HashedPassword) {
			matchedID = pw.ID
			break
		}
	}

	if matchedID == "" {
		return false, nil
	}

	// Re-acquire write lock only to update LastUsedAt on the latest state.
	f.mu.Lock()
	defer f.mu.Unlock()

	latest, err := f.loadLocked()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to reload storage for LastUsedAt: %v\n", err)
		return true, nil
	}
	for i, pw := range latest.Passwords {
		if pw.ID == matchedID {
			latest.Passwords[i].LastUsedAt = time.Now()
			if err := writeJSONFile(f.filePath, latest); err != nil {
				fmt.Fprintf(os.Stderr, "Warning: failed to update LastUsedAt: %v\n", err)
			}
			break
		}
	}

	return true, nil
}
