// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package status

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/fatih/color"
)

// StatusFetcher retrieves the current SystemStatus.
type StatusFetcher func(ctx context.Context) (*SystemStatus, error)

// RunStatusCommandWithFetcher implements the `darkpipe status` CLI command using
// a caller-supplied local StatusFetcher and CLI alert path.
func RunStatusCommandWithFetcher(args []string, localFetcher StatusFetcher, alertPath string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	jsonOutput := fs.Bool("json", false, "Output JSON for scripting/Home Assistant integration")
	watch := fs.Bool("watch", false, "Auto-refresh every N seconds")
	watchInterval := fs.Int("watch-interval", 5, "Refresh interval in seconds (for --watch mode)")
	statusURL := fs.String("url", os.Getenv("DARKPIPE_STATUS_URL"), "Status API URL (e.g. http://localhost:8090/status/api)")

	fs.Parse(args)

	fetcher := newStatusFetcher(*statusURL, localFetcher)

	if *watch {
		runWatchMode(fetcher, *watchInterval, *jsonOutput, alertPath)
	} else {
		os.Exit(runOnce(fetcher, *jsonOutput, alertPath))
	}
}

func newStatusFetcher(rawURL string, localFetcher StatusFetcher) StatusFetcher {
	if strings.TrimSpace(rawURL) != "" {
		client := &http.Client{Timeout: 10 * time.Second}
		return func(ctx context.Context) (*SystemStatus, error) {
			return fetchStatusFromURL(ctx, client, rawURL)
		}
	}
	if localFetcher != nil {
		return localFetcher
	}
	return func(context.Context) (*SystemStatus, error) {
		return nil, fmt.Errorf("status fetcher not configured")
	}
}

func fetchStatusFromURL(ctx context.Context, client *http.Client, rawURL string) (*SystemStatus, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("invalid status URL: %w", err)
	}
	if parsed.Path == "" || parsed.Path == "/" {
		parsed.Path = "/status/api"
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("create status request: %w", err)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch status: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status API returned HTTP %d", resp.StatusCode)
	}

	var status SystemStatus
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		return nil, fmt.Errorf("decode status response: %w", err)
	}
	return &status, nil
}

func runOnce(fetcher StatusFetcher, jsonOutput bool, alertPath string) int {
	return runStatusOnceWithAlertPath(context.Background(), fetcher, jsonOutput, alertPath, os.Stderr)
}

func runStatusOnce(ctx context.Context, fetcher StatusFetcher, jsonOutput bool, errOut io.Writer) int {
	return runStatusOnceWithAlertPath(ctx, fetcher, jsonOutput, "", errOut)
}

func runStatusOnceWithAlertPath(ctx context.Context, fetcher StatusFetcher, jsonOutput bool, alertPath string, errOut io.Writer) int {
	status, err := fetcher(ctx)
	if err != nil {
		fmt.Fprintf(errOut, "Error: %v\n", err)
		return 1
	}

	if jsonOutput {
		if err := DisplayStatusJSON(status); err != nil {
			fmt.Fprintf(errOut, "Error: %v\n", err)
			return 1
		}
	} else {
		DisplayStatusWithAlertPath(status, alertPath)
	}

	return exitCodeForStatus(status)
}

func exitCodeForStatus(status *SystemStatus) int {
	if status == nil || status.OverallStatus == "unhealthy" {
		return 1
	}
	return 0
}

func runWatchMode(fetcher StatusFetcher, interval int, jsonOutput bool, alertPath string) {
	if interval <= 0 {
		interval = 5
	}
	ticker := time.NewTicker(time.Duration(interval) * time.Second)
	defer ticker.Stop()

	for {
		clearTerminal()
		runOnce(fetcher, jsonOutput, alertPath)
		<-ticker.C
	}
}

func clearTerminal() {
	fmt.Print("\033[H\033[2J")
}

// DisplayStatus outputs the system status in human-readable format.
func DisplayStatus(status *SystemStatus) {
	DisplayStatusWithAlertPath(status, "")
}

// DisplayStatusWithAlertPath outputs the system status in human-readable format
// and checks for pending CLI alerts at alertPath.
func DisplayStatusWithAlertPath(status *SystemStatus, alertPath string) {
	green := color.New(color.FgGreen).SprintFunc()
	yellow := color.New(color.FgYellow).SprintFunc()
	red := color.New(color.FgRed).SprintFunc()

	statusColor := green
	statusText := "HEALTHY"
	switch status.OverallStatus {
	case "degraded":
		statusColor = yellow
		statusText = "DEGRADED"
	case "unhealthy":
		statusColor = red
		statusText = "UNHEALTHY"
	}

	fmt.Println("DarkPipe System Status")
	fmt.Println("======================")
	fmt.Printf("Overall: %s\n\n", statusColor(statusText))

	// Services section
	fmt.Println("Services:")
	for _, check := range status.Health.Checks {
		checkStatus := green("OK")
		if check.Status != "ok" {
			checkStatus = red("FAIL")
		}
		fmt.Printf("  %-20s %s\n", check.Name+":", checkStatus)
	}
	fmt.Println()

	// Mail Queue section
	fmt.Println("Mail Queue:")
	fmt.Printf("  Depth:    %d\n", status.Queue.Depth)
	fmt.Printf("  Deferred: %d\n", status.Queue.Deferred)
	fmt.Printf("  Stuck:    %d\n", status.Queue.Stuck)
	fmt.Println()

	// Recent Deliveries section
	fmt.Println("Recent Deliveries (last 24h):")
	fmt.Printf("  Delivered: %d\n", status.Delivery.Delivered)
	fmt.Printf("  Deferred:  %d\n", status.Delivery.Deferred)
	fmt.Printf("  Bounced:   %d\n", status.Delivery.Bounced)
	fmt.Println()

	// Certificates section
	fmt.Println("Certificates:")
	for _, cert := range status.Certificates.Certificates {
		daysLeft := cert.DaysLeft
		certStatus := green("OK")
		if cert.ShouldCritical {
			certStatus = red("CRITICAL")
		} else if cert.ShouldWarn {
			certStatus = yellow("WARNING")
		}

		certName := cert.Subject
		if certName == "" {
			certName = cert.Path
		}

		fmt.Printf("  %-30s %3d days remaining (%s)\n", certName+":", daysLeft, certStatus)
	}
	fmt.Println()

	// Check for pending CLI alerts
	checkCLIAlerts(alertPath)
}

// DisplayStatusJSON outputs the system status as JSON
func DisplayStatusJSON(status *SystemStatus) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(status)
}

// checkCLIAlerts looks for pending alerts in the CLI alerts file
func checkCLIAlerts(alertPath string) {
	if alertPath == "" {
		alertPath = os.Getenv("MONITOR_CLI_ALERT_PATH")
	}
	if alertPath == "" {
		alertPath = "/data/monitoring/cli-alerts.json"
	}

	// Check if file exists and has content
	info, err := os.Stat(alertPath)
	if err != nil || info.Size() == 0 {
		return
	}

	// Count lines in NDJSON file
	data, err := os.ReadFile(alertPath)
	if err != nil {
		return
	}

	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	count := 0
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}

	if count > 0 {
		yellow := color.New(color.FgYellow).SprintFunc()
		fmt.Printf("%s\n", yellow(fmt.Sprintf("WARNING: %d pending alert(s). Run 'darkpipe alerts' to view.", count)))
	}
}
