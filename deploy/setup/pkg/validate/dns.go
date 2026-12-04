// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package validate

import (
	"fmt"
	"strings"
	"time"

	"github.com/miekg/dns"
)

// DefaultTimeout is the default network timeout used by Checker.
const DefaultTimeout = 5 * time.Second

// DefaultDNSServers are the default DNS resolvers used by Checker.
var DefaultDNSServers = []string{
	"8.8.8.8:53",        // Google DNS
	"1.1.1.1:53",        // Cloudflare DNS
	"208.67.222.222:53", // OpenDNS
}

// Checker performs DNS and SMTP validation against configurable resolvers and timeouts.
type Checker struct {
	DNSServers []string
	Timeout    time.Duration
}

// NewChecker returns a Checker configured with default DNS servers and timeout.
func NewChecker() *Checker {
	servers := make([]string, len(DefaultDNSServers))
	copy(servers, DefaultDNSServers)
	return &Checker{
		DNSServers: servers,
		Timeout:    DefaultTimeout,
	}
}

func (c *Checker) timeout() time.Duration {
	if c == nil || c.Timeout <= 0 {
		return DefaultTimeout
	}
	return c.Timeout
}

func (c *Checker) servers() []string {
	if c == nil || len(c.DNSServers) == 0 {
		return DefaultDNSServers
	}
	return c.DNSServers
}

func (c *Checker) dnsClient() *dns.Client {
	return &dns.Client{Timeout: c.timeout()}
}

func (c *Checker) queryRecords(name string, qtype uint16) ([]dns.RR, error) {
	client := c.dnsClient()
	m := new(dns.Msg)
	m.SetQuestion(dns.Fqdn(name), qtype)

	var lastErr error
	for _, server := range c.servers() {
		r, _, err := client.Exchange(m, server)
		if err != nil {
			lastErr = err
			continue
		}
		if r != nil && len(r.Answer) > 0 {
			return r.Answer, nil
		}
		lastErr = nil
	}

	return nil, lastErr
}

// ValidateDomain checks if a domain has valid MX and A/AAAA records.
func (c *Checker) ValidateDomain(domain string) error {
	mx, err := c.queryRecords(domain, dns.TypeMX)
	if err != nil || len(mx) == 0 {
		return fmt.Errorf("no MX records found for %s - set up DNS before running setup", domain)
	}

	a, err := c.queryRecords(domain, dns.TypeA)
	if err == nil && len(a) > 0 {
		return nil
	}

	aaaa, err := c.queryRecords(domain, dns.TypeAAAA)
	if err == nil && len(aaaa) > 0 {
		return nil
	}

	return fmt.Errorf("no A or AAAA records found for %s - set up DNS before running setup", domain)
}

// ValidateSPF checks if a domain has an SPF record.
func (c *Checker) ValidateSPF(domain string) (bool, error) {
	return c.hasTXTPrefix(domain, "v=spf1")
}

// ValidateDKIM checks if a DKIM key record exists.
func (c *Checker) ValidateDKIM(domain, selector string) (bool, error) {
	dkimDomain := fmt.Sprintf("%s._domainkey.%s", selector, domain)
	ans, err := c.queryRecords(dkimDomain, dns.TypeTXT)
	if err != nil {
		return false, err
	}
	return len(ans) > 0, nil
}

// ValidateDMARC checks if a DMARC record exists.
func (c *Checker) ValidateDMARC(domain string) (bool, error) {
	dmarcDomain := fmt.Sprintf("_dmarc.%s", domain)
	return c.hasTXTPrefix(dmarcDomain, "v=DMARC1")
}

func (c *Checker) hasTXTPrefix(name, prefix string) (bool, error) {
	client := c.dnsClient()
	m := new(dns.Msg)
	m.SetQuestion(dns.Fqdn(name), dns.TypeTXT)

	var lastErr error
	responded := false
	for _, server := range c.servers() {
		r, _, err := client.Exchange(m, server)
		if err != nil {
			lastErr = err
			continue
		}
		responded = true
		if r == nil {
			continue
		}
		for _, ans := range r.Answer {
			if txt, ok := ans.(*dns.TXT); ok {
				for _, str := range txt.Txt {
					if strings.HasPrefix(str, prefix) {
						return true, nil
					}
				}
			}
		}
	}

	if !responded && lastErr != nil {
		return false, lastErr
	}
	return false, nil
}

// ValidateDomain checks if a domain has valid MX and A/AAAA records using default settings.
func ValidateDomain(domain string) error {
	return NewChecker().ValidateDomain(domain)
}

// ValidateSPF checks if a domain has an SPF record using default settings.
func ValidateSPF(domain string) (bool, error) {
	return NewChecker().ValidateSPF(domain)
}

// ValidateDKIM checks if a DKIM key record exists using default settings.
func ValidateDKIM(domain, selector string) (bool, error) {
	return NewChecker().ValidateDKIM(domain, selector)
}

// ValidateDMARC checks if a DMARC record exists using default settings.
func ValidateDMARC(domain string) (bool, error) {
	return NewChecker().ValidateDMARC(domain)
}
