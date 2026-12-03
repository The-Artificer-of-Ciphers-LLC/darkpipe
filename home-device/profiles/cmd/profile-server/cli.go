// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/darkpipe/darkpipe/profiles/pkg/onboarding"
	"github.com/darkpipe/darkpipe/profiles/pkg/qrcode"
)

// RunQRCommand implements the CLI QR code generation command.
func RunQRCommand(args []string) {
	fs := flag.NewFlagSet("qr", flag.ExitOnError)
	outPath := fs.String("out", "", "Write QR PNG to file")
	pngPath := fs.String("png", "", "Deprecated alias for --out")
	profileServerURL := fs.String("server", os.Getenv("PROFILE_SERVER_URL"), "Profile server URL (default: from PROFILE_SERVER_URL env var)")
	jsonOutput := fs.Bool("json", false, "Output JSON metadata")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: %s qr <email@domain> [--out <file>] [--json] [--server <url>]\n\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "Generates a QR code onboarding artifact.\n\n")
		fmt.Fprintf(os.Stderr, "Arguments:\n")
		fmt.Fprintf(os.Stderr, "  email       Email address for device setup\n\n")
		fmt.Fprintf(os.Stderr, "Options:\n")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		log.Fatalf("Error parsing flags: %v", err)
	}
	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(1)
	}

	email := fs.Arg(0)
	if *outPath == "" && *pngPath != "" {
		*outPath = *pngPath
	}

	if *profileServerURL != "" {
		runServerQRCommand(email, *profileServerURL, *outPath, *jsonOutput)
		return
	}

	log.Println("WARNING: Running without --server uses an ephemeral local token store; the generated URL will not be recognized by a running profile-server instance. Pass --server <url> or set PROFILE_SERVER_URL to use the server.")

	hostname := os.Getenv("MAIL_HOSTNAME")
	if hostname == "" {
		hostname = "mail.example.com"
		log.Printf("WARNING: MAIL_HOSTNAME not set, using default: %s", hostname)
	}

	tokenStore := qrcode.NewMemoryTokenStore()
	module := onboarding.New(nil, tokenStore, nil, onboarding.Config{Hostname: hostname})

	profileURL, tokenExpiry, err := module.GenerateQRURL(email)
	if err != nil {
		log.Fatalf("Failed to generate QR URL: %v", err)
	}

	if *outPath != "" {
		pngData, err := qrcode.GenerateQRCodePNG(profileURL, 256)
		if err != nil {
			log.Fatalf("Failed to generate QR code PNG: %v", err)
		}
		if err := os.WriteFile(*outPath, pngData, 0o644); err != nil {
			log.Fatalf("Failed to write QR code file: %v", err)
		}
	}

	if *jsonOutput {
		payload := map[string]any{
			"email":       email,
			"url":         profileURL,
			"expires_at":  tokenExpiry.Format(time.RFC3339),
			"expires_in":  time.Until(tokenExpiry).Round(time.Second).String(),
			"output_path": *outPath,
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return
	}

	if *outPath != "" {
		fmt.Printf("QR code saved to: %s\n", *outPath)
		fmt.Printf("URL: %s\n", profileURL)
		fmt.Printf("Token expires: %s (%s)\n", tokenExpiry.Format(time.RFC3339), time.Until(tokenExpiry).Round(time.Second))
		return
	}

	terminalQR, err := qrcode.GenerateQRCodeTerminal(profileURL)
	if err != nil {
		log.Fatalf("Failed to generate terminal QR code: %v", err)
	}
	fmt.Println()
	fmt.Println(terminalQR)
	fmt.Println()
	fmt.Printf("URL: %s\n", profileURL)
	fmt.Printf("Token expires: %s (%s)\n", tokenExpiry.Format(time.RFC3339), time.Until(tokenExpiry).Round(time.Second))
	fmt.Println()
	fmt.Println("Instructions:")
	fmt.Println("  1. Scan this QR code with your phone camera")
	fmt.Println("  2. Follow the prompts to install the mail profile")
	fmt.Println("  3. Your device will be configured automatically")
	fmt.Println()
	fmt.Println("Note: This token can only be used once and expires in 15 minutes")
}

func runServerQRCommand(email, profileServerURL, outPath string, jsonOutput bool) {
	qrURL, err := profileServerQRURL(profileServerURL, email)
	if err != nil {
		log.Fatalf("Invalid profile server URL: %v", err)
	}
	if outPath == "" {
		log.Fatalf("Server QR mode requires --out because the profile server returns a PNG artifact")
	}

	pngData, err := fetchServerQR(qrURL)
	if err != nil {
		log.Fatalf("Failed to fetch server QR code: %v", err)
	}
	if err := os.WriteFile(outPath, pngData, 0o644); err != nil {
		log.Fatalf("Failed to write QR code file: %v", err)
	}

	if jsonOutput {
		payload := map[string]any{
			"email":       email,
			"url":         qrURL,
			"output_path": outPath,
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return
	}

	fmt.Printf("QR code saved to: %s\n", outPath)
	fmt.Printf("URL: %s\n", qrURL)
}

func profileServerQRURL(profileServerURL, email string) (string, error) {
	base, err := url.Parse(profileServerURL)
	if err != nil {
		return "", err
	}
	if base.Scheme == "" || base.Host == "" {
		return "", fmt.Errorf("expected absolute URL with scheme and host")
	}
	base.Path = strings.TrimRight(base.Path, "/") + "/qr/generate"
	query := base.Query()
	query.Set("email", email)
	base.RawQuery = query.Encode()
	return base.String(), nil
}

func fetchServerQR(qrURL string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, qrURL, nil)
	if err != nil {
		return nil, err
	}
	if adminPass := os.Getenv("ADMIN_PASSWORD"); adminPass != "" {
		adminUser := os.Getenv("ADMIN_USER")
		if adminUser == "" {
			adminUser = "admin"
		}
		req.SetBasicAuth(adminUser, adminPass)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("profile server returned %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	return body, nil
}

func init() {}
