package validate

import (
	"fmt"
	"net"
	"testing"
	"time"
)

func TestValidateSMTPPort_OpenPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to start listener: %v", err)
	}
	defer ln.Close()

	port := ln.Addr().(*net.TCPAddr).Port

	if err := ValidateSMTPPort("127.0.0.1", port, 2*time.Second); err != nil {
		t.Errorf("ValidateSMTPPort on open port returned error: %v", err)
	}
}

func TestValidateSMTPPort_ClosedPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to get unused port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	err = ValidateSMTPPort("127.0.0.1", port, 500*time.Millisecond)
	if err == nil {
		t.Error("ValidateSMTPPort on closed port should return error")
	}
}

func TestValidateSMTPBanner_ValidBanner(t *testing.T) {
	// Start a fake SMTP server that sends a 220 banner
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to start listener: %v", err)
	}
	defer ln.Close()

	port := ln.Addr().(*net.TCPAddr).Port

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprintf(conn, "220 mail.example.com ESMTP ready\r\n")
	}()

	// Call ValidateSMTPBanner directly against the mock listener port
	checker := &Checker{Timeout: 2 * time.Second}
	if err := checker.ValidateSMTPBanner("127.0.0.1", port); err != nil {
		t.Errorf("ValidateSMTPBanner returned unexpected error: %v", err)
	}
}

func TestValidateSMTPBanner_InvalidBanner(t *testing.T) {
	// Start a fake server that sends a non-220 banner
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to start listener: %v", err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprintf(conn, "421 Service not available\r\n")
	}()

	port := ln.Addr().(*net.TCPAddr).Port

	if err := ValidateSMTPBanner("127.0.0.1", port); err == nil {
		t.Error("expected ValidateSMTPBanner to return error for non-220 banner")
	}
}

func TestValidateSMTPPort_ErrorMessage(t *testing.T) {
	// Verify the error message mentions VPS provider guidance
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to get unused port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	err = ValidateSMTPPort("127.0.0.1", port, 500*time.Millisecond)
	if err == nil {
		t.Fatal("expected error")
	}

	errMsg := err.Error()
	if len(errMsg) == 0 {
		t.Error("error message should not be empty")
	}
	// The error should mention VPS provider
	if !containsSubstring(errMsg, "VPS") {
		t.Errorf("error message should mention VPS provider guidance, got: %s", errMsg)
	}
}

func containsSubstring(s, substr string) bool {
	return len(s) >= len(substr) && searchString(s, substr)
}

func searchString(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
