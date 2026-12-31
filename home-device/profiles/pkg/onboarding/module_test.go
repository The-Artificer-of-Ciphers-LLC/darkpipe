// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package onboarding

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/darkpipe/darkpipe/profiles/pkg/apppassword"
	"github.com/darkpipe/darkpipe/profiles/pkg/mobileconfig"
	"github.com/darkpipe/darkpipe/profiles/pkg/qrcode"
)

type testAppPasswordStore struct {
	created        []apppassword.AppPassword
	plainPasswords []string
	revoked        []string
}

func (s *testAppPasswordStore) Create(email, deviceName, plainPassword string) (*apppassword.AppPassword, error) {
	id := fmt.Sprintf("pw-%d", len(s.created)+1)
	ap := apppassword.AppPassword{
		ID:         id,
		Email:      email,
		DeviceName: deviceName,
	}
	s.created = append(s.created, ap)
	s.plainPasswords = append(s.plainPasswords, plainPassword)
	return &ap, nil
}

func (s *testAppPasswordStore) List(email string) ([]apppassword.AppPassword, error) {
	var out []apppassword.AppPassword
	for _, password := range s.created {
		if password.Email == email {
			out = append(out, password)
		}
	}
	return out, nil
}

func (s *testAppPasswordStore) Revoke(id string) error {
	s.revoked = append(s.revoked, id)
	return nil
}

func (s *testAppPasswordStore) Verify(email, plainPassword string) (bool, error) {
	return true, nil
}

// testIssuingStore stands in for a mail server that generates app
// passwords itself (Stalwart 1.x).
type testIssuingStore struct {
	testAppPasswordStore
	issued []string
}

func (s *testIssuingStore) Create(email, deviceName, plainPassword string) (*apppassword.AppPassword, error) {
	return nil, apppassword.ErrServerIssuedSecret
}

func (s *testIssuingStore) Issue(email, deviceName string) (*apppassword.AppPassword, string, error) {
	ap := apppassword.AppPassword{
		ID:         fmt.Sprintf("issued-%d", len(s.created)+1),
		Email:      email,
		DeviceName: deviceName,
	}
	secret := fmt.Sprintf("app_secret%d", len(s.created)+1)
	s.created = append(s.created, ap)
	s.issued = append(s.issued, secret)
	return &ap, secret, nil
}

func newTestModule(store *testAppPasswordStore, profileGen *mobileconfig.ProfileGenerator) (*DefaultModule, qrcode.TokenStore) {
	return newTestModuleWithStore(store, profileGen)
}

func newTestModuleWithStore(store apppassword.Store, profileGen *mobileconfig.ProfileGenerator) (*DefaultModule, qrcode.TokenStore) {
	tokens := qrcode.NewMemoryTokenStore()
	module := New(profileGen, tokens, store, Config{
		Domain:      "example.com",
		Hostname:    "mail.example.com",
		CalDAVURL:   "https://mail.example.com/caldav",
		CardDAVURL:  "https://mail.example.com/carddav",
		CalDAVPort:  443,
		CardDAVPort: 443,
	}).(*DefaultModule)
	return module, tokens
}

func TestConsumeSetupIntentGeneratesPasswordByDefaultAndConsumesToken(t *testing.T) {
	store := &testAppPasswordStore{}
	module, _ := newTestModule(store, &mobileconfig.ProfileGenerator{})

	intent, err := module.issueSetupIntent(setupIntentInput{
		Email:      "test@example.com",
		DeviceName: "Laptop",
		Platform:   PlatformOther,
	})
	if err != nil {
		t.Fatalf("issueSetupIntent failed: %v", err)
	}

	setup, err := module.consumeSetupIntent(consumeSetupInput{Token: intent.Token})
	if err != nil {
		t.Fatalf("consumeSetupIntent failed: %v", err)
	}
	if err := apppassword.ValidateAppPasswordFormat(setup.AppPassword); err != nil {
		t.Fatalf("generated password failed format policy: %v", err)
	}
	if len(store.created) != 1 {
		t.Fatalf("created passwords = %d, want 1", len(store.created))
	}
	if store.created[0].Email != "test@example.com" || store.created[0].DeviceName != "Laptop" {
		t.Fatalf("created password = %+v, want email test@example.com and device Laptop", store.created[0])
	}
	if store.plainPasswords[0] != setup.AppPassword {
		t.Fatalf("stored plaintext input = %q, want generated setup password", store.plainPasswords[0])
	}

	_, err = module.consumeSetupIntent(consumeSetupInput{Token: intent.Token})
	var usedErr ErrUsedToken
	if !errors.As(err, &usedErr) {
		t.Fatalf("second consume err = %T, want ErrUsedToken", err)
	}
}

func TestConsumeSetupIntentAcceptsSuppliedPasswordAndConsumesToken(t *testing.T) {
	store := &testAppPasswordStore{}
	module, _ := newTestModule(store, &mobileconfig.ProfileGenerator{})

	intent, err := module.issueSetupIntent(setupIntentInput{
		Email:      "test@example.com",
		DeviceName: "Tablet",
		Platform:   PlatformAndroid,
	})
	if err != nil {
		t.Fatalf("issueSetupIntent failed: %v", err)
	}

	setup, err := module.consumeSetupIntent(consumeSetupInput{
		Token:               intent.Token,
		SuppliedAppPassword: "ABCD-EFGH-JKLM-NPQR",
	})
	if err != nil {
		t.Fatalf("consumeSetupIntent failed: %v", err)
	}
	if setup.AppPassword != "ABCD-EFGH-JKLM-NPQR" {
		t.Fatalf("AppPassword = %q, want supplied password", setup.AppPassword)
	}
	if len(store.plainPasswords) != 1 || store.plainPasswords[0] != "ABCD-EFGH-JKLM-NPQR" {
		t.Fatalf("plainPasswords = %v, want supplied password recorded once", store.plainPasswords)
	}

	_, err = module.consumeSetupIntent(consumeSetupInput{Token: intent.Token})
	var usedErr ErrUsedToken
	if !errors.As(err, &usedErr) {
		t.Fatalf("second consume err = %T, want ErrUsedToken", err)
	}
}

func TestConsumeSetupIntentRejectsInvalidSuppliedPasswordAndAllowsRetry(t *testing.T) {
	store := &testAppPasswordStore{}
	module, _ := newTestModule(store, &mobileconfig.ProfileGenerator{})

	intent, err := module.issueSetupIntent(setupIntentInput{
		Email:      "test@example.com",
		DeviceName: "Laptop",
		Platform:   PlatformOther,
	})
	if err != nil {
		t.Fatalf("issueSetupIntent failed: %v", err)
	}

	_, err = module.consumeSetupIntent(consumeSetupInput{
		Token:               intent.Token,
		SuppliedAppPassword: "not-valid",
	})
	var formatErr ErrInvalidAppPasswordFormat
	if !errors.As(err, &formatErr) {
		t.Fatalf("err = %T, want ErrInvalidAppPasswordFormat", err)
	}
	if len(store.created) != 0 {
		t.Fatalf("created passwords = %d, want 0", len(store.created))
	}

	setup, err := module.consumeSetupIntent(consumeSetupInput{
		Token:               intent.Token,
		SuppliedAppPassword: "ABCD-EFGH-JKLM-NPQR",
	})
	if err != nil {
		t.Fatalf("retry consumeSetupIntent failed: %v", err)
	}
	if setup.AppPassword != "ABCD-EFGH-JKLM-NPQR" {
		t.Fatalf("retry AppPassword = %q, want supplied password", setup.AppPassword)
	}
}

func TestConsumeSetupIntentRollsBackPasswordWhenArtifactGenerationFailsAndAllowsRetry(t *testing.T) {
	store := &testAppPasswordStore{}
	module, _ := newTestModule(store, nil)

	intent, err := module.issueSetupIntent(setupIntentInput{
		Email:      "test@example.com",
		DeviceName: "Phone",
		Platform:   PlatformIOS,
	})
	if err != nil {
		t.Fatalf("issueSetupIntent failed: %v", err)
	}

	for attempt := 1; attempt <= 2; attempt++ {
		_, _, err = module.GenerateMobileConfigFromToken(intent.Token)
		var genErr ErrGenerationFailure
		if !errors.As(err, &genErr) {
			t.Fatalf("attempt %d err = %T, want ErrGenerationFailure", attempt, err)
		}
	}
	if len(store.created) != 2 {
		t.Fatalf("created passwords = %d, want 2 failed attempts", len(store.created))
	}
	if got, want := store.revoked, []string{"pw-1", "pw-2"}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("revoked = %v, want %v", got, want)
	}
}

func TestConsumeSetupIntentMapsInvalidAndExpiredTokensWithoutProvisioning(t *testing.T) {
	tests := []struct {
		name    string
		token   func(t *testing.T, tokens qrcode.TokenStore) string
		wantErr func(error) bool
	}{
		{
			name: "invalid token",
			token: func(t *testing.T, tokens qrcode.TokenStore) string {
				return "missing-token"
			},
			wantErr: func(err error) bool {
				var target ErrInvalidToken
				return errors.As(err, &target)
			},
		},
		{
			name: "expired token",
			token: func(t *testing.T, tokens qrcode.TokenStore) string {
				token, err := tokens.CreateIntent("test@example.com", "Phone", string(PlatformOther), time.Now().Add(-time.Minute))
				if err != nil {
					t.Fatalf("CreateIntent failed: %v", err)
				}
				return token
			},
			wantErr: func(err error) bool {
				var target ErrExpiredToken
				return errors.As(err, &target)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &testAppPasswordStore{}
			module, tokens := newTestModule(store, &mobileconfig.ProfileGenerator{})

			_, _, err := module.GenerateMobileConfigFromToken(tt.token(t, tokens))
			if !tt.wantErr(err) {
				t.Fatalf("err = %T, want mapped token error", err)
			}
			if len(store.created) != 0 {
				t.Fatalf("created passwords = %d, want 0", len(store.created))
			}
		})
	}
}

func TestIssueOnboardingDefersIOSPasswordCreationUntilProfileDownload(t *testing.T) {
	store := &testAppPasswordStore{}
	module, _ := newTestModule(store, &mobileconfig.ProfileGenerator{})

	issued, err := module.IssueOnboarding(OnboardingIssueInput{
		Email:      "test@example.com",
		DeviceName: "iPhone",
		Platform:   PlatformIOS,
	})
	if err != nil {
		t.Fatalf("IssueOnboarding failed: %v", err)
	}
	if !issued.Deferred {
		t.Fatal("Deferred = false, want true")
	}
	if issued.AppPassword != "" {
		t.Fatalf("AppPassword = %q, want empty before token consumption", issued.AppPassword)
	}
	if len(store.created) != 0 {
		t.Fatalf("created passwords = %d, want 0 before token consumption", len(store.created))
	}
	if issued.Token == "" || issued.Setup == nil || issued.Setup.ProfileURL == "" || issued.Setup.QRCodeData == "" {
		t.Fatalf("issued setup missing token/profile URL/QR data: %+v", issued)
	}

	profileData, email, err := module.GenerateMobileConfigFromToken(issued.Token)
	if err != nil {
		t.Fatalf("GenerateMobileConfigFromToken failed: %v", err)
	}
	if len(profileData) == 0 || email != "test@example.com" {
		t.Fatalf("GenerateMobileConfigFromToken = (%d bytes, %q), want non-empty for test@example.com", len(profileData), email)
	}
	if len(store.created) != 1 {
		t.Fatalf("created passwords = %d, want 1 after token consumption", len(store.created))
	}
}

func TestIssueOnboardingConsumesNonAppleSetupImmediately(t *testing.T) {
	store := &testAppPasswordStore{}
	module, _ := newTestModule(store, &mobileconfig.ProfileGenerator{})

	issued, err := module.IssueOnboarding(OnboardingIssueInput{
		Email:               "test@example.com",
		DeviceName:          "Android",
		Platform:            PlatformAndroid,
		SuppliedAppPassword: "ABCD-EFGH-JKLM-NPQR",
	})
	if err != nil {
		t.Fatalf("IssueOnboarding failed: %v", err)
	}
	if issued.Deferred {
		t.Fatal("Deferred = true, want false")
	}
	if issued.AppPassword != "ABCD-EFGH-JKLM-NPQR" {
		t.Fatalf("AppPassword = %q, want supplied password", issued.AppPassword)
	}
	if len(store.plainPasswords) != 1 || store.plainPasswords[0] != "ABCD-EFGH-JKLM-NPQR" {
		t.Fatalf("plainPasswords = %v, want supplied password stored once", store.plainPasswords)
	}

	_, _, err = module.GenerateMobileConfigFromToken(issued.Token)
	var usedErr ErrUsedToken
	if !errors.As(err, &usedErr) {
		t.Fatalf("second consume err = %T, want ErrUsedToken", err)
	}
}

func TestIssueOnboardingRejectsSuppliedPasswordForProfileDownload(t *testing.T) {
	store := &testAppPasswordStore{}
	module, _ := newTestModule(store, &mobileconfig.ProfileGenerator{})

	_, err := module.IssueOnboarding(OnboardingIssueInput{
		Email:               "test@example.com",
		DeviceName:          "iPhone",
		Platform:            PlatformIOS,
		SuppliedAppPassword: "ABCD-EFGH-JKLM-NPQR",
	})
	var unsupported ErrSuppliedAppPasswordUnsupported
	if !errors.As(err, &unsupported) {
		t.Fatalf("err = %T, want ErrSuppliedAppPasswordUnsupported", err)
	}
	if len(store.created) != 0 {
		t.Fatalf("created passwords = %d, want 0", len(store.created))
	}
}

func TestIssueOnboardingRejectsInvalidSuppliedPasswordBeforeProvisioning(t *testing.T) {
	store := &testAppPasswordStore{}
	module, _ := newTestModule(store, &mobileconfig.ProfileGenerator{})

	_, err := module.IssueOnboarding(OnboardingIssueInput{
		Email:               "test@example.com",
		DeviceName:          "Android",
		Platform:            PlatformAndroid,
		SuppliedAppPassword: "not-valid",
	})
	var formatErr ErrInvalidAppPasswordFormat
	if !errors.As(err, &formatErr) {
		t.Fatalf("err = %T, want ErrInvalidAppPasswordFormat", err)
	}
	if len(store.created) != 0 {
		t.Fatalf("created passwords = %d, want 0", len(store.created))
	}
}

func TestPublicBaseURLOverridesHostnameForQRAndAutoconfigURLs(t *testing.T) {
	tokens := qrcode.NewMemoryTokenStore()
	module := New(&mobileconfig.ProfileGenerator{}, tokens, &testAppPasswordStore{}, Config{
		Domain:        "example.com",
		Hostname:      "mail.local",
		PublicBaseURL: "https://webmail.example.com/",
	})

	qrURL, _, err := module.GenerateQRURL("test@example.com")
	if err != nil {
		t.Fatalf("GenerateQRURL failed: %v", err)
	}
	if !strings.HasPrefix(qrURL, "https://webmail.example.com/profile/download?token=") {
		t.Fatalf("qrURL = %q, want prefix https://webmail.example.com/profile/download?token=", qrURL)
	}

	issued, err := module.IssueOnboarding(OnboardingIssueInput{
		Email:               "test@example.com",
		DeviceName:          "Android",
		Platform:            PlatformAndroid,
		SuppliedAppPassword: "ABCD-EFGH-JKLM-NPQR",
	})
	if err != nil {
		t.Fatalf("IssueOnboarding failed: %v", err)
	}
	if !strings.HasPrefix(issued.Setup.ProfileURL, "https://webmail.example.com/.well-known/autoconfig/mail/config-v1.1.xml") {
		t.Fatalf("android ProfileURL = %q, want public base URL", issued.Setup.ProfileURL)
	}
}

func TestGenerateQRURLUsesIntentPathForProfileDownload(t *testing.T) {
	store := &testAppPasswordStore{}
	module, _ := newTestModule(store, &mobileconfig.ProfileGenerator{})

	qrURL, _, err := module.GenerateQRURL("qruser@example.com")
	if err != nil {
		t.Fatalf("GenerateQRURL failed: %v", err)
	}
	_, token, ok := strings.Cut(qrURL, "token=")
	if !ok || token == "" {
		t.Fatalf("qrURL = %q, missing token", qrURL)
	}
	data, email, err := module.GenerateMobileConfigFromToken(token)
	if err != nil {
		t.Fatalf("GenerateMobileConfigFromToken failed: %v", err)
	}
	if len(data) == 0 || email != "qruser@example.com" {
		t.Fatalf("got (%d bytes, %q), want non-empty profile for qruser@example.com", len(data), email)
	}
}

func TestConsumeSetupIntentUsesServerIssuedSecret(t *testing.T) {
	store := &testIssuingStore{}
	module, _ := newTestModuleWithStore(store, &mobileconfig.ProfileGenerator{})

	issued, err := module.IssueOnboarding(OnboardingIssueInput{
		Email:      "test@example.com",
		DeviceName: "Laptop",
		Platform:   PlatformOther,
	})
	if err != nil {
		t.Fatalf("IssueOnboarding failed: %v", err)
	}
	if len(store.issued) != 1 || issued.AppPassword != store.issued[0] {
		t.Fatalf("AppPassword = %q, want the server-issued secret %v", issued.AppPassword, store.issued)
	}
	if store.created[0].Email != "test@example.com" || store.created[0].DeviceName != "Laptop" {
		t.Fatalf("issued password = %+v, want email test@example.com and device Laptop", store.created[0])
	}
}

func TestConsumeSetupIntentRollsBackServerIssuedSecretWhenArtifactGenerationFails(t *testing.T) {
	store := &testIssuingStore{}
	module, _ := newTestModuleWithStore(store, nil)

	issued, err := module.IssueOnboarding(OnboardingIssueInput{
		Email:      "test@example.com",
		DeviceName: "Phone",
		Platform:   PlatformIOS,
	})
	if err != nil {
		t.Fatalf("IssueOnboarding failed: %v", err)
	}
	_, _, err = module.GenerateMobileConfigFromToken(issued.Token)
	var genErr ErrGenerationFailure
	if !errors.As(err, &genErr) {
		t.Fatalf("err = %T, want ErrGenerationFailure", err)
	}
	if len(store.revoked) != 1 || store.revoked[0] != "issued-1" {
		t.Fatalf("revoked = %v, want [issued-1]", store.revoked)
	}
}

func TestSuppliedPasswordRejectedWhenServerIssuesSecrets(t *testing.T) {
	store := &testIssuingStore{}
	module, _ := newTestModuleWithStore(store, &mobileconfig.ProfileGenerator{})

	_, err := module.IssueOnboarding(OnboardingIssueInput{
		Email:               "test@example.com",
		DeviceName:          "Tablet",
		Platform:            PlatformAndroid,
		SuppliedAppPassword: "ABCD-EFGH-JKLM-NPQR",
	})
	var unsupported ErrSuppliedAppPasswordUnsupported
	if !errors.As(err, &unsupported) || !unsupported.ServerIssued {
		t.Fatalf("IssueOnboarding err = %#v, want ErrSuppliedAppPasswordUnsupported with ServerIssued", err)
	}
	if len(store.created) != 0 {
		t.Fatalf("created passwords = %d, want 0", len(store.created))
	}
}
