package healtheval

import "testing"

func TestEvaluateHealthy(t *testing.T) {
	m := New(Policy{})
	res := m.Evaluate(Snapshot{HealthStatus: "up", Checks: []Check{{Name: "imap", Status: "ok"}}})
	if res.Status != "healthy" {
		t.Fatalf("want healthy, got %s", res.Status)
	}
}

func TestEvaluateCriticalWins(t *testing.T) {
	m := New(Policy{})
	res := m.Evaluate(Snapshot{HealthStatus: "down", QueueDepth: 100, Checks: []Check{{Name: "imap", Status: "error"}}})
	if res.Status != "unhealthy" {
		t.Fatalf("want unhealthy, got %s", res.Status)
	}
	if len(res.Triggered) == 0 {
		t.Fatal("expected triggered rules")
	}
}

func TestEvaluateDegraded(t *testing.T) {
	m := New(Policy{})
	res := m.Evaluate(Snapshot{HealthStatus: "up", QueueDepth: 60})
	if res.Status != "degraded" {
		t.Fatalf("want degraded, got %s", res.Status)
	}
}

func TestEvaluateExpiredCertWithHasCerts(t *testing.T) {
	m := New(Policy{})
	for _, days := range []int{0, -1, -30} {
		res := m.Evaluate(Snapshot{
			HealthStatus:        "up",
			HasCerts:            true,
			DaysUntilCertExpiry: days,
		})
		if res.Status != "unhealthy" {
			t.Fatalf("days=%d: want unhealthy, got %s", days, res.Status)
		}
		found := false
		for _, r := range res.Triggered {
			if r.ID == "cert.expiry.critical" {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("days=%d: expected cert.expiry.critical rule, got %+v", days, res.Triggered)
		}
	}
}

func TestEvaluateNoCertsZeroDays(t *testing.T) {
	m := New(Policy{})
	res := m.Evaluate(Snapshot{
		HealthStatus:        "up",
		HasCerts:            false,
		DaysUntilCertExpiry: 0,
	})
	if res.Status != "healthy" {
		t.Fatalf("want healthy when HasCerts=false, got %s", res.Status)
	}
}

func TestEvaluateTunnelFailureAttributed(t *testing.T) {
	m := New(Policy{})
	res := m.Evaluate(Snapshot{
		HealthStatus: "up",
		Checks: []Check{
			{Name: "imap", Status: "ok"},
			{Name: "tunnel", Status: "error", Message: "handshake stale"},
		},
	})
	if res.Status != "unhealthy" {
		t.Fatalf("want unhealthy when tunnel check fails, got %s", res.Status)
	}
	foundTunnel := false
	for _, r := range res.Triggered {
		if r.ID == "tunnel.down" && r.Severity == "unhealthy" {
			foundTunnel = true
		}
	}
	if !foundTunnel {
		t.Fatalf("expected tunnel.down rule, got %+v", res.Triggered)
	}
}

func TestEvaluateCriticalDoesNotDuplicateWarn(t *testing.T) {
	m := New(Policy{})
	res := m.Evaluate(Snapshot{
		HealthStatus:        "up",
		QueueDepth:          250,
		HasCerts:            true,
		DaysUntilCertExpiry: 5,
	})
	ids := make(map[string]bool)
	for _, r := range res.Triggered {
		ids[r.ID] = true
	}
	if !ids["queue.depth.critical"] || ids["queue.depth.warn"] {
		t.Fatalf("expected only queue.depth.critical, got %+v", res.Triggered)
	}
	if !ids["cert.expiry.critical"] || ids["cert.expiry.warn"] {
		t.Fatalf("expected only cert.expiry.critical, got %+v", res.Triggered)
	}
}
