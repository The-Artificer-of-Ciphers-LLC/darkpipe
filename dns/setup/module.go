// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package setup

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/darkpipe/darkpipe/dns/authtest"
	"github.com/darkpipe/darkpipe/dns/config"
	"github.com/darkpipe/darkpipe/dns/dkim"
	"github.com/darkpipe/darkpipe/dns/provider"
	_ "github.com/darkpipe/darkpipe/dns/provider/cloudflare"
	_ "github.com/darkpipe/darkpipe/dns/provider/route53"
	"github.com/darkpipe/darkpipe/dns/records"
	"github.com/darkpipe/darkpipe/dns/validator"
)

type PlanInput struct {
	Domain             string
	RelayHostname      string
	RelayIP            string
	DKIMKeyDir         string
	DKIMSelectorPrefix string
	DKIMKeyBits        int
	DMARCPolicy        string
	DMARCRUA           string
	DMARCRUF           string
	// MailHostname is the name mail apps use for IMAP (993) and submission
	// (587), usually the home device's MAIL_HOSTNAME. SRV records are only
	// generated when it is set, because the relay serves neither port.
	MailHostname string
}

type ApplyOptions struct {
	DryRun bool
}

type ValidateInput struct {
	Domain             string
	RelayHostname      string
	RelayIP            string
	DKIMSelectorPrefix string
	// MailHostname, when set, turns on the SRV checks and requires the SRV
	// targets to be this name. When empty the SRV checks are skipped.
	MailHostname string
}

type RotateInput struct {
	Domain             string
	DKIMKeyDir         string
	DKIMSelectorPrefix string
	DKIMKeyBits        int
	Force              bool
	LastRotationPath   string
	Apply              bool
}

type AuthTestInput struct {
	Domain        string
	RelayHostname string
	To            string
	PrivateKey    *rsa.PrivateKey
	Selector      string
}

type Plan struct {
	Domain        string
	RelayHostname string
	RelayIP       string
	Selector      string
	Records       records.AllRecords
}

type ApplyResult struct {
	Applied int                 `json:"applied"`
	Skipped int                 `json:"skipped"`
	Failed  int                 `json:"failed"`
	Records []RecordApplyResult `json:"records"`
}

type ValidateResult struct {
	AllPassed    bool
	Report       validator.ValidationReport
	PTR          validator.PTRResult
	SRV          validator.CheckResult
	Autodiscover validator.CheckResult
}

type RotateResult struct {
	OldSelector string
	NewSelector string
	Record      records.DKIMRecord
	ApplyResult *ApplyResult
}

type ErrManualGuideRequired = provider.ErrManualGuideRequired

// ErrRotationNotDue is returned by RotateDKIM when rotation is attempted within the same quarter without Force.
var ErrRotationNotDue = errors.New("DKIM rotation not due (still in same quarter)")

// Validator validates DNS records for a domain.
type Validator interface {
	Validate(ctx context.Context, domain, relayIP, relayHostname, mailHostname, selector string) (*ValidateResult, error)
}

type defaultValidator struct {
	servers []string
}

func (v defaultValidator) Validate(ctx context.Context, domain, relayIP, relayHostname, mailHostname, selector string) (*ValidateResult, error) {
	checker := validator.NewChecker(v.servers)
	report := checker.CheckAll(ctx, domain, relayIP, relayHostname, selector)
	ptrResult := validator.CheckPTR(ctx, relayIP, relayHostname)
	var srvResult validator.CheckResult
	if mailHostname == "" {
		srvResult = validator.CheckResult{
			RecordType: "SRV",
			Name:       fmt.Sprintf("_imaps._tcp.%s and _submission._tcp.%s", domain, domain),
			Actual:     "Skipped: pass --mail-hostname to check SRV records",
			Pass:       true,
		}
	} else {
		srvResult = checker.CheckSRV(ctx, domain, mailHostname)
	}
	cnameResult := checker.CheckAutodiscoverCNAMEs(ctx, domain, relayHostname)

	return &ValidateResult{
		AllPassed:    report.AllPassed && ptrResult.Pass && srvResult.Pass && cnameResult.Pass,
		Report:       report,
		PTR:          ptrResult,
		SRV:          srvResult,
		Autodiscover: cnameResult,
	}, nil
}

// AuthTester sends a DKIM-signed test email via the configured relay.
type AuthTester interface {
	SendTestEmail(ctx context.Context, cfg authtest.TestEmailConfig) error
}

// AuthTesterFunc adapts a function to AuthTester.
type AuthTesterFunc func(ctx context.Context, cfg authtest.TestEmailConfig) error

func (f AuthTesterFunc) SendTestEmail(ctx context.Context, cfg authtest.TestEmailConfig) error {
	return f(ctx, cfg)
}

// Dependencies holds injectable runtime seams for Module.
type Dependencies struct {
	Resolver   provider.Resolver
	Validator  Validator
	AuthTester AuthTester
	Now        func() time.Time
}

// DefaultDependencies returns production Dependencies using the default provider registry.
func DefaultDependencies() Dependencies {
	return DefaultDependenciesWithConfig(nil)
}

// DefaultDependenciesWithConfig returns production Dependencies wired with cfg.
func DefaultDependenciesWithConfig(cfg *config.DNSConfig) Dependencies {
	var servers []string
	if cfg != nil {
		servers = cfg.DNSServers
	}
	return Dependencies{
		Resolver:   provider.NewDetectionResolver(provider.DefaultRegistry(), nil, cfg),
		Validator:  defaultValidator{servers: servers},
		AuthTester: AuthTesterFunc(authtest.SendTestEmail),
		Now:        time.Now,
	}
}

type Module interface {
	Plan(ctx context.Context, in PlanInput) (*Plan, *rsa.PrivateKey, error)
	Apply(ctx context.Context, plan *Plan, opts ApplyOptions) (*ApplyResult, error)
	Validate(ctx context.Context, in ValidateInput) (*ValidateResult, error)
	RotateDKIM(ctx context.Context, in RotateInput) (*RotateResult, error)
	SendAuthTest(ctx context.Context, in AuthTestInput) error
}

type DefaultModule struct {
	deps Dependencies
}

// New constructs a Module with injected Dependencies, filling nil fields from DefaultDependencies.
func New(deps Dependencies) Module {
	defaults := DefaultDependencies()
	if deps.Resolver == nil {
		deps.Resolver = defaults.Resolver
	}
	if deps.Validator == nil {
		deps.Validator = defaults.Validator
	}
	if deps.AuthTester == nil {
		deps.AuthTester = defaults.AuthTester
	}
	if deps.Now == nil {
		deps.Now = defaults.Now
	}
	return &DefaultModule{deps: deps}
}

// NewDefault constructs a Module with DefaultDependencies.
func NewDefault() Module {
	return New(DefaultDependencies())
}

func (m *DefaultModule) Plan(ctx context.Context, in PlanInput) (*Plan, *rsa.PrivateKey, error) {
	_ = ctx
	prefix := in.DKIMSelectorPrefix
	if prefix == "" {
		prefix = "darkpipe"
	}
	keyBits := in.DKIMKeyBits
	if keyBits == 0 {
		keyBits = 2048
	}
	selector := dkim.GenerateSelector(prefix, m.deps.Now())
	privateKeyPath := filepath.Join(in.DKIMKeyDir, selector+".private.pem")

	var privateKey *rsa.PrivateKey
	if _, err := os.Stat(privateKeyPath); os.IsNotExist(err) {
		key, err := dkim.GenerateKeyPair(keyBits)
		if err != nil {
			return nil, nil, err
		}
		if err := dkim.SaveKeyPair(key, in.DKIMKeyDir, selector); err != nil {
			return nil, nil, err
		}
		privateKey = key
	} else {
		key, err := dkim.LoadPrivateKey(privateKeyPath)
		if err != nil {
			return nil, nil, err
		}
		privateKey = key
	}

	publicKeyBase64, err := dkim.PublicKeyBase64(&privateKey.PublicKey)
	if err != nil {
		return nil, nil, err
	}

	allRecords := records.AllRecords{
		Domain: in.Domain,
		SPF:    records.GenerateSPF(in.Domain, in.RelayIP, nil),
		DKIM:   records.GenerateDKIMRecord(in.Domain, selector, publicKeyBase64),
		DMARC: records.GenerateDMARC(in.Domain, records.DMARCOptions{
			Policy: in.DMARCPolicy,
			RUA:    in.DMARCRUA,
			RUF:    in.DMARCRUF,
		}),
		MX:                 records.GenerateMX(in.Domain, in.RelayHostname, 10),
		AutodiscoverCNAMEs: records.GenerateAutodiscoverCNAME(in.Domain, in.RelayHostname),
	}
	if in.MailHostname != "" {
		allRecords.SRV = records.GenerateSRVRecords(in.Domain, in.MailHostname)
	}

	return &Plan{
		Domain:        in.Domain,
		RelayHostname: in.RelayHostname,
		RelayIP:       in.RelayIP,
		Selector:      selector,
		Records:       allRecords,
	}, privateKey, nil
}

func (m *DefaultModule) Apply(ctx context.Context, plan *Plan, opts ApplyOptions) (*ApplyResult, error) {
	recs := flattenRecords(plan)
	if opts.DryRun {
		result := &ApplyResult{Records: make([]RecordApplyResult, 0, len(recs))}
		for _, rec := range recs {
			result.Records = append(result.Records, RecordApplyResult{
				RecordType: rec.Type,
				Name:       rec.Name,
				Action:     "skip",
				ReasonCode: "dry_run",
				Reason:     "dry-run mode: no changes applied",
				Retryable:  false,
			})
			result.Skipped++
		}
		return result, nil
	}

	adapter, err := NewProviderAdapterWithResolver(ctx, m.deps.Resolver, plan.Domain)
	if err != nil {
		return nil, err
	}

	result := &ApplyResult{Records: []RecordApplyResult{}}
	for _, rec := range recs {
		ar := adapter.ApplyRecord(ctx, rec)
		result.Records = append(result.Records, ar)
		switch ar.Action {
		case "create", "update":
			result.Applied++
		case "skip":
			result.Skipped++
		default:
			result.Failed++
		}
	}
	return result, nil
}

func (m *DefaultModule) Validate(ctx context.Context, in ValidateInput) (*ValidateResult, error) {
	prefix := in.DKIMSelectorPrefix
	if prefix == "" {
		prefix = "darkpipe"
	}
	selector := dkim.GenerateSelector(prefix, m.deps.Now())
	return m.deps.Validator.Validate(ctx, in.Domain, in.RelayIP, in.RelayHostname, in.MailHostname, selector)
}

func (m *DefaultModule) RotateDKIM(ctx context.Context, in RotateInput) (*RotateResult, error) {
	prefix := in.DKIMSelectorPrefix
	if prefix == "" {
		prefix = "darkpipe"
	}
	keyBits := in.DKIMKeyBits
	if keyBits == 0 {
		keyBits = 2048
	}
	lastRotationPath := in.LastRotationPath
	if lastRotationPath == "" {
		lastRotationPath = filepath.Join(in.DKIMKeyDir, ".last-rotation")
	}

	now := m.deps.Now()
	if !in.Force {
		due, err := isRotationDue(lastRotationPath, now)
		if err != nil {
			return nil, fmt.Errorf("failed to check rotation status: %w", err)
		}
		if !due {
			return nil, ErrRotationNotDue
		}
	}

	oldSelector := dkim.GenerateSelector(prefix, now)
	newSelector := dkim.GenerateSelector(prefix, now.AddDate(0, 3, 0))

	privateKey, err := dkim.GenerateKeyPair(keyBits)
	if err != nil {
		return nil, err
	}
	if err := dkim.SaveKeyPair(privateKey, in.DKIMKeyDir, newSelector); err != nil {
		return nil, err
	}
	publicKeyBase64, err := dkim.PublicKeyBase64(&privateKey.PublicKey)
	if err != nil {
		return nil, err
	}
	rec := records.GenerateDKIMRecord(in.Domain, newSelector, publicKeyBase64)

	var applyRes *ApplyResult
	if in.Apply {
		adapter, err := NewProviderAdapterWithResolver(ctx, m.deps.Resolver, in.Domain)
		if err != nil {
			return nil, err
		}
		ar := adapter.ApplyRecord(ctx, provider.Record{
			Type:    "TXT",
			Name:    rec.Domain,
			Content: rec.Value,
			TTL:     300,
		})
		applyRes = &ApplyResult{Records: []RecordApplyResult{ar}}
		switch ar.Action {
		case "create", "update":
			applyRes.Applied++
		case "skip":
			applyRes.Skipped++
		default:
			applyRes.Failed++
		}
	}

	if err := os.MkdirAll(filepath.Dir(lastRotationPath), 0755); err != nil {
		return nil, fmt.Errorf("failed to create last rotation directory: %w", err)
	}
	if err := os.WriteFile(lastRotationPath, []byte(now.Format(time.RFC3339)), 0644); err != nil {
		return nil, fmt.Errorf("failed to write last rotation timestamp: %w", err)
	}

	return &RotateResult{
		OldSelector: oldSelector,
		NewSelector: newSelector,
		Record:      rec,
		ApplyResult: applyRes,
	}, nil
}

func isRotationDue(lastRotationPath string, now time.Time) (bool, error) {
	data, err := os.ReadFile(lastRotationPath)
	if err != nil {
		if os.IsNotExist(err) {
			return true, nil
		}
		return false, fmt.Errorf("failed to read last rotation file: %w", err)
	}
	lastRotation, err := time.Parse(time.RFC3339, strings.TrimSpace(string(data)))
	if err != nil {
		return false, fmt.Errorf("failed to parse last rotation timestamp: %w", err)
	}
	nowQuarter := (int(now.Month())-1)/3 + 1
	lastQuarter := (int(lastRotation.Month())-1)/3 + 1
	return now.Year() != lastRotation.Year() || nowQuarter != lastQuarter, nil
}

func (m *DefaultModule) SendAuthTest(ctx context.Context, in AuthTestInput) error {
	testCfg := authtest.TestEmailConfig{
		From:         fmt.Sprintf("test@%s", in.Domain),
		To:           in.To,
		RelayHost:    in.RelayHostname,
		RelayPort:    25,
		DKIMKey:      in.PrivateKey,
		DKIMDomain:   in.Domain,
		DKIMSelector: in.Selector,
	}
	return m.deps.AuthTester.SendTestEmail(ctx, testCfg)
}

func flattenRecords(plan *Plan) []provider.Record {
	ttl := 300
	recs := []provider.Record{
		{Type: "TXT", Name: plan.Records.SPF.Domain, Content: plan.Records.SPF.Value, TTL: ttl},
		{Type: "TXT", Name: plan.Records.DKIM.Domain, Content: plan.Records.DKIM.Value, TTL: ttl},
		{Type: "TXT", Name: plan.Records.DMARC.Domain, Content: plan.Records.DMARC.Value, TTL: ttl},
	}
	mxP := plan.Records.MX.Priority
	recs = append(recs, provider.Record{Type: "MX", Name: plan.Records.MX.Domain, Content: plan.Records.MX.Hostname, TTL: ttl, Priority: &mxP})
	relayHost := plan.RelayHostname
	if relayHost == "" {
		relayHost = plan.Records.MX.Hostname
	}
	if relayHost != "" && plan.RelayIP != "" {
		recs = append(recs, provider.Record{Type: "A", Name: relayHost, Content: plan.RelayIP, TTL: ttl})
	}
	for _, c := range plan.Records.AutodiscoverCNAMEs {
		recs = append(recs, provider.Record{Type: "CNAME", Name: c.Name, Content: c.Target, TTL: ttl})
	}
	for _, s := range plan.Records.SRV {
		content := fmt.Sprintf("%d %d %d %s", s.Priority, s.Weight, s.Port, s.Target)
		name := fmt.Sprintf("%s.%s.%s", s.Service, s.Proto, s.Domain)
		recs = append(recs, provider.Record{Type: "SRV", Name: name, Content: content, TTL: ttl})
	}
	return recs
}
