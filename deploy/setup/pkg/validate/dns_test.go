// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 The Artificer of Ciphers, LLC

package validate

import (
	"net"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func startMockDNSServer(t *testing.T, handler dns.HandlerFunc) string {
	t.Helper()

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen UDP: %v", err)
	}

	var started sync.WaitGroup
	started.Add(1)
	srv := &dns.Server{
		PacketConn:        pc,
		Handler:           handler,
		NotifyStartedFunc: started.Done,
	}

	go func() {
		_ = srv.ActivateAndServe()
	}()

	started.Wait()
	t.Cleanup(func() {
		_ = srv.Shutdown()
	})

	return pc.LocalAddr().String()
}

func TestNewChecker_Defaults(t *testing.T) {
	c := NewChecker()
	if c.Timeout != 5*time.Second {
		t.Errorf("Timeout = %v, want 5s", c.Timeout)
	}
	wantServers := []string{"8.8.8.8:53", "1.1.1.1:53", "208.67.222.222:53"}
	if len(c.DNSServers) != len(wantServers) {
		t.Fatalf("DNSServers len = %d, want %d", len(c.DNSServers), len(wantServers))
	}
	for i, s := range wantServers {
		if c.DNSServers[i] != s {
			t.Errorf("DNSServers[%d] = %q, want %q", i, c.DNSServers[i], s)
		}
	}
}

func TestCheckerValidateDomain_MXAndA(t *testing.T) {
	addr := startMockDNSServer(t, func(w dns.ResponseWriter, r *dns.Msg) {
		resp := new(dns.Msg)
		resp.SetReply(r)
		q := r.Question[0]
		switch q.Qtype {
		case dns.TypeMX:
			resp.Answer = append(resp.Answer, &dns.MX{
				Hdr:        dns.RR_Header{Name: q.Name, Rrtype: dns.TypeMX, Class: dns.ClassINET, Ttl: 60},
				Preference: 10,
				Mx:         "mail.example.com.",
			})
		case dns.TypeA:
			resp.Answer = append(resp.Answer, &dns.A{
				Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
				A:   net.ParseIP("192.0.2.1"),
			})
		}
		_ = w.WriteMsg(resp)
	})

	c := &Checker{DNSServers: []string{addr}, Timeout: 2 * time.Second}
	if err := c.ValidateDomain("example.com"); err != nil {
		t.Fatalf("ValidateDomain returned unexpected error: %v", err)
	}
}

func TestCheckerValidateDomain_MXAndAAAA(t *testing.T) {
	addr := startMockDNSServer(t, func(w dns.ResponseWriter, r *dns.Msg) {
		resp := new(dns.Msg)
		resp.SetReply(r)
		q := r.Question[0]
		switch q.Qtype {
		case dns.TypeMX:
			resp.Answer = append(resp.Answer, &dns.MX{
				Hdr:        dns.RR_Header{Name: q.Name, Rrtype: dns.TypeMX, Class: dns.ClassINET, Ttl: 60},
				Preference: 10,
				Mx:         "mail.example.com.",
			})
		case dns.TypeAAAA:
			resp.Answer = append(resp.Answer, &dns.AAAA{
				Hdr:  dns.RR_Header{Name: q.Name, Rrtype: dns.TypeAAAA, Class: dns.ClassINET, Ttl: 60},
				AAAA: net.ParseIP("2001:db8::1"),
			})
		}
		_ = w.WriteMsg(resp)
	})

	c := &Checker{DNSServers: []string{addr}, Timeout: 2 * time.Second}
	if err := c.ValidateDomain("example.com"); err != nil {
		t.Fatalf("ValidateDomain returned unexpected error: %v", err)
	}
}

func TestCheckerValidateDomain_MissingMX(t *testing.T) {
	addr := startMockDNSServer(t, func(w dns.ResponseWriter, r *dns.Msg) {
		resp := new(dns.Msg)
		resp.SetReply(r)
		_ = w.WriteMsg(resp)
	})

	c := &Checker{DNSServers: []string{addr}, Timeout: 2 * time.Second}
	if err := c.ValidateDomain("example.com"); err == nil {
		t.Fatal("ValidateDomain should fail when MX record is missing")
	}
}

func TestCheckerValidateDomain_MissingAAndAAAA(t *testing.T) {
	addr := startMockDNSServer(t, func(w dns.ResponseWriter, r *dns.Msg) {
		resp := new(dns.Msg)
		resp.SetReply(r)
		q := r.Question[0]
		if q.Qtype == dns.TypeMX {
			resp.Answer = append(resp.Answer, &dns.MX{
				Hdr:        dns.RR_Header{Name: q.Name, Rrtype: dns.TypeMX, Class: dns.ClassINET, Ttl: 60},
				Preference: 10,
				Mx:         "mail.example.com.",
			})
		}
		_ = w.WriteMsg(resp)
	})

	c := &Checker{DNSServers: []string{addr}, Timeout: 2 * time.Second}
	if err := c.ValidateDomain("example.com"); err == nil {
		t.Fatal("ValidateDomain should fail when both A and AAAA records are missing")
	}
}

func TestCheckerValidateSPF_DKIM_DMARC(t *testing.T) {
	addr := startMockDNSServer(t, func(w dns.ResponseWriter, r *dns.Msg) {
		resp := new(dns.Msg)
		resp.SetReply(r)
		q := r.Question[0]
		if q.Qtype == dns.TypeTXT {
			switch q.Name {
			case "example.com.":
				resp.Answer = append(resp.Answer, &dns.TXT{
					Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 60},
					Txt: []string{"v=spf1 mx -all"},
				})
			case "default._domainkey.example.com.":
				resp.Answer = append(resp.Answer, &dns.TXT{
					Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 60},
					Txt: []string{"v=DKIM1; k=rsa; p=MIIBIjAN"},
				})
			case "_dmarc.example.com.":
				resp.Answer = append(resp.Answer, &dns.TXT{
					Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 60},
					Txt: []string{"v=DMARC1; p=quarantine"},
				})
			}
		}
		_ = w.WriteMsg(resp)
	})

	c := &Checker{DNSServers: []string{addr}, Timeout: 2 * time.Second}

	ok, err := c.ValidateSPF("example.com")
	if err != nil || !ok {
		t.Fatalf("ValidateSPF(example.com) = (%v, %v), want (true, nil)", ok, err)
	}
	ok, err = c.ValidateSPF("missing.example")
	if err != nil || ok {
		t.Fatalf("ValidateSPF(missing.example) = (%v, %v), want (false, nil)", ok, err)
	}

	ok, err = c.ValidateDKIM("example.com", "default")
	if err != nil || !ok {
		t.Fatalf("ValidateDKIM(example.com, default) = (%v, %v), want (true, nil)", ok, err)
	}
	ok, err = c.ValidateDKIM("example.com", "other")
	if err != nil || ok {
		t.Fatalf("ValidateDKIM(example.com, other) = (%v, %v), want (false, nil)", ok, err)
	}

	ok, err = c.ValidateDMARC("example.com")
	if err != nil || !ok {
		t.Fatalf("ValidateDMARC(example.com) = (%v, %v), want (true, nil)", ok, err)
	}
	ok, err = c.ValidateDMARC("missing.example")
	if err != nil || ok {
		t.Fatalf("ValidateDMARC(missing.example) = (%v, %v), want (false, nil)", ok, err)
	}
}
