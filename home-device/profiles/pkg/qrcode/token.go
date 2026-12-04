// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package qrcode

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"sync"
	"time"
)

// TokenStore manages single-use QR code tokens with expiry.
type TokenStore interface {
	// Create generates a new single-use token for the given email.
	Create(email string, expiresAt time.Time) (token string, err error)

	// CreateIntent generates a single-use token with setup intent metadata.
	CreateIntent(email, deviceName, platform string, expiresAt time.Time) (token string, err error)

	// Validate checks token state and returns associated email only when valid.
	// Tokens are single-use: on successful validation, the token is immediately marked as used.
	Validate(token string) (email string, state ValidationState, err error)

	// Consume runs fn for a valid token and marks it used only when fn succeeds.
	Consume(token string, fn func(Token) error) (intent Token, state ValidationState, err error)

	// Invalidate marks a token as used (for explicit revocation).
	Invalidate(token string) error

	// Cleanup removes expired tokens. Should be called periodically.
	Cleanup()
}

// ValidationState is the token validation outcome.
type ValidationState string

const (
	ValidationStateValid   ValidationState = "valid"
	ValidationStateInvalid ValidationState = "invalid"
	ValidationStateExpired ValidationState = "expired"
	ValidationStateUsed    ValidationState = "used"
)

// Token represents a single-use QR code token.
type Token struct {
	Email      string
	Token      string
	DeviceName string
	Platform   string
	ExpiresAt  time.Time
	Used       bool
	CreatedAt  time.Time
}

// MemoryTokenStore is an in-memory implementation of TokenStore with thread safety.
type MemoryTokenStore struct {
	mu        sync.RWMutex
	tokens    map[string]*Token
	stopCh    chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

// NewMemoryTokenStore creates a new in-memory token store.
func NewMemoryTokenStore() *MemoryTokenStore {
	store := &MemoryTokenStore{
		tokens: make(map[string]*Token),
		stopCh: make(chan struct{}),
		done:   make(chan struct{}),
	}

	// Start cleanup goroutine (runs every 5 minutes)
	go func() {
		defer close(store.done)
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-store.stopCh:
				return
			case <-ticker.C:
				store.Cleanup()
			}
		}
	}()

	return store
}

// Close stops the background cleanup goroutine and waits for it to exit.
func (s *MemoryTokenStore) Close() error {
	s.closeOnce.Do(func() {
		if s.stopCh != nil {
			close(s.stopCh)
		}
	})
	if s.done != nil {
		<-s.done
	}
	return nil
}

// Create generates a new single-use token for the given email.
func (s *MemoryTokenStore) Create(email string, expiresAt time.Time) (string, error) {
	return s.CreateIntent(email, "", "", expiresAt)
}

// CreateIntent generates a single-use token with setup intent metadata.
func (s *MemoryTokenStore) CreateIntent(email, deviceName, platform string, expiresAt time.Time) (string, error) {
	token, err := GenerateSecureToken()
	if err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}

	t := &Token{
		Email:      email,
		Token:      token,
		DeviceName: deviceName,
		Platform:   platform,
		ExpiresAt:  expiresAt,
		Used:       false,
		CreatedAt:  time.Now(),
	}

	s.mu.Lock()
	s.tokens[token] = t
	s.mu.Unlock()

	return token, nil
}

// Validate checks if a token is valid and returns the associated email.
// On successful validation, the token is immediately marked as used (single-use enforcement).
func (s *MemoryTokenStore) Validate(token string) (string, ValidationState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	t, exists := s.tokens[token]
	if !exists {
		return "", ValidationStateInvalid, nil
	}

	// Check if already used
	if t.Used {
		return "", ValidationStateUsed, nil
	}

	// Check if expired
	if time.Now().After(t.ExpiresAt) {
		return "", ValidationStateExpired, nil
	}

	// Mark as used IMMEDIATELY to prevent race conditions
	t.Used = true

	return t.Email, ValidationStateValid, nil
}

// Consume runs fn for a valid token and marks it used only when fn succeeds.
func (s *MemoryTokenStore) Consume(token string, fn func(Token) error) (Token, ValidationState, error) {
	s.mu.Lock()
	t, exists := s.tokens[token]
	if !exists {
		s.mu.Unlock()
		return Token{}, ValidationStateInvalid, nil
	}
	if t.Used {
		s.mu.Unlock()
		return Token{}, ValidationStateUsed, nil
	}
	if time.Now().After(t.ExpiresAt) {
		s.mu.Unlock()
		return Token{}, ValidationStateExpired, nil
	}

	// Mark as used before releasing the lock so concurrent callers cannot double-consume.
	t.Used = true
	intent := *t
	s.mu.Unlock()

	if err := fn(intent); err != nil {
		s.mu.Lock()
		if cur, ok := s.tokens[token]; ok && cur == t {
			cur.Used = false
		}
		s.mu.Unlock()
		return intent, ValidationStateValid, err
	}

	return intent, ValidationStateValid, nil
}

// Invalidate marks a token as used (for explicit revocation).
func (s *MemoryTokenStore) Invalidate(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	t, exists := s.tokens[token]
	if !exists {
		return fmt.Errorf("token not found")
	}

	t.Used = true
	return nil
}

// Cleanup removes expired tokens from the store.
func (s *MemoryTokenStore) Cleanup() {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	for token, t := range s.tokens {
		if now.After(t.ExpiresAt) {
			delete(s.tokens, token)
		}
	}
}

// GenerateSecureToken generates a cryptographically secure token.
// Uses 32 bytes from crypto/rand, base64url-encoded (no padding) for 256-bit entropy per NIST recommendations.
func GenerateSecureToken() (string, error) {
	b := make([]byte, 32) // 256 bits
	_, err := rand.Read(b)
	if err != nil {
		return "", fmt.Errorf("crypto/rand read: %w", err)
	}

	// Use base64 URL encoding without padding (URL-safe)
	return base64.RawURLEncoding.EncodeToString(b), nil
}
