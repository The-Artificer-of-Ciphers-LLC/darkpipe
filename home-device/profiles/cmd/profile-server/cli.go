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
	if err := runQR(args, os.Stdout, os.Stderr, http.DefaultClient); err != nil {
		log.Fatal(err)
	}
}

func runQR(args []string, stdout, stderr io.Writer, httpClient *http.Client) error {
	fs := flag.NewFlagSet("qr", flag.ContinueOnError)
	fs.SetOutput(stderr)
	outPath := fs.String("out", "", "Write QR PNG to file")
	pngPath := fs.String("png", "", "Deprecated alias for --out")
	profileServerURL := fs.String("server", os.Getenv("PROFILE_SERVER_URL"), "Profile server URL (default: from PROFILE_SERVER_URL env var)")
	jsonOutput := fs.Bool("json", false, "Output JSON metadata")

	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: %s qr <email@domain> [--out <file>] [--json] [--server <url>]\n\n", os.Args[0])
		fmt.Fprintf(stderr, "Generates a QR code onboarding artifact.\n\n")
		fmt.Fprintf(stderr, "Arguments:\n")
		fmt.Fprintf(stderr, "  email       Email address for device setup\n\n")
		fmt.Fprintf(stderr, "Options:\n")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("error parsing flags: %w", err)
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return fmt.Errorf("expected exactly 1 email argument")
	}

	email := fs.Arg(0)
	if *outPath == "" && *pngPath != "" {
		*outPath = *pngPath
	}

	if *profileServerURL != "" {
		return runServerQRCommand(email, *profileServerURL, *outPath, *jsonOutput, stdout, httpClient)
	}

	log.Println("WARNING: Running without --server uses an ephemeral local token store; the generated URL will not be recognized by a running profile-server instance. Pass --server <url> or set PROFILE_SERVER_URL to use the server.")

	hostname := os.Getenv("MAIL_HOSTNAME")
	if hostname == "" {
		hostname = "mail.example.com"
		log.Printf("WARNING: MAIL_HOSTNAME not set, using default: %s", hostname)
	}

	tokenStore := qrcode.NewMemoryTokenStore()
	defer func() {
		_ = tokenStore.Close()
	}()
	module := onboarding.New(nil, tokenStore, nil, onboarding.Config{Hostname: hostname})

	profileURL, tokenExpiry, err := module.GenerateQRURL(email)
	if err != nil {
		return fmt.Errorf("failed to generate QR URL: %w", err)
	}

	if *outPath != "" {
		pngData, err := qrcode.GenerateQRCodePNG(profileURL, 256)
		if err != nil {
			return fmt.Errorf("failed to generate QR code PNG: %w", err)
		}
		if err := os.WriteFile(*outPath, pngData, 0o644); err != nil {
			return fmt.Errorf("failed to write QR code file: %w", err)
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
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	}

	if *outPath != "" {
		fmt.Fprintf(stdout, "QR code saved to: %s\n", *outPath)
		fmt.Fprintf(stdout, "URL: %s\n", profileURL)
		fmt.Fprintf(stdout, "Token expires: %s (%s)\n", tokenExpiry.Format(time.RFC3339), time.Until(tokenExpiry).Round(time.Second))
		return nil
	}

	terminalQR, err := qrcode.GenerateQRCodeTerminal(profileURL)
	if err != nil {
		return fmt.Errorf("failed to generate terminal QR code: %w", err)
	}
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, terminalQR)
	fmt.Fprintln(stdout)
	fmt.Fprintf(stdout, "URL: %s\n", profileURL)
	fmt.Fprintf(stdout, "Token expires: %s (%s)\n", tokenExpiry.Format(time.RFC3339), time.Until(tokenExpiry).Round(time.Second))
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "Instructions:")
	fmt.Fprintln(stdout, "  1. Scan this QR code with your phone camera")
	fmt.Fprintln(stdout, "  2. Follow the prompts to install the mail profile")
	fmt.Fprintln(stdout, "  3. Your device will be configured automatically")
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "Note: This token can only be used once and expires in 15 minutes")
	return nil
}

func runServerQRCommand(email, profileServerURL, outPath string, jsonOutput bool, stdout io.Writer, httpClient *http.Client) error {
	qrURL, err := profileServerQRURL(profileServerURL, email)
	if err != nil {
		return fmt.Errorf("invalid profile server URL: %w", err)
	}
	if outPath == "" {
		return fmt.Errorf("server QR mode requires --out because the profile server returns a PNG artifact")
	}

	pngData, err := fetchServerQR(qrURL, httpClient)
	if err != nil {
		return fmt.Errorf("failed to fetch server QR code: %w", err)
	}
	if err := os.WriteFile(outPath, pngData, 0o644); err != nil {
		return fmt.Errorf("failed to write QR code file: %w", err)
	}

	if jsonOutput {
		payload := map[string]any{
			"email":       email,
			"url":         qrURL,
			"output_path": outPath,
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	}

	fmt.Fprintf(stdout, "QR code saved to: %s\n", outPath)
	fmt.Fprintf(stdout, "URL: %s\n", qrURL)
	return nil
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

func fetchServerQR(qrURL string, httpClient *http.Client) ([]byte, error) {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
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

	resp, err := httpClient.Do(req)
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
