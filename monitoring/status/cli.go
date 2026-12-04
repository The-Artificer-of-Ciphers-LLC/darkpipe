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

	"github.com/darkpipe/darkpipe/monitoring/cert"
	"github.com/darkpipe/darkpipe/monitoring/delivery"
	"github.com/darkpipe/darkpipe/monitoring/health"
	"github.com/darkpipe/darkpipe/monitoring/queue"
	"github.com/fatih/color"
)

// StatusFetcher retrieves the current SystemStatus.
type StatusFetcher func(ctx context.Context) (*SystemStatus, error)

// RunStatusCommand implements the `darkpipe status` CLI command
func RunStatusCommand(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	jsonOutput := fs.Bool("json", false, "Output JSON for scripting/Home Assistant integration")
	watch := fs.Bool("watch", false, "Auto-refresh every N seconds")
	watchInterval := fs.Int("watch-interval", 5, "Refresh interval in seconds (for --watch mode)")
	statusURL := fs.String("url", os.Getenv("DARKPIPE_STATUS_URL"), "Status API URL (e.g. http://localhost:8090/status/api)")

	fs.Parse(args)

	fetcher := newStatusFetcher(*statusURL)

	if *watch {
		runWatchMode(fetcher, *watchInterval, *jsonOutput)
	} else {
		os.Exit(runOnce(fetcher, *jsonOutput))
	}
}

func newStatusFetcher(rawURL string) StatusFetcher {
	if strings.TrimSpace(rawURL) != "" {
		client := &http.Client{Timeout: 10 * time.Second}
		return func(ctx context.Context) (*SystemStatus, error) {
			return fetchStatusFromURL(ctx, client, rawURL)
		}
	}
	aggregator := initializeAggregator()
	return aggregator.GetStatus
}

func initializeAggregator() *StatusAggregator {
	healthChecker := health.NewChecker()
	healthChecker.RegisterCheck("postfix", health.CheckPostfix)
	healthChecker.RegisterCheck("imap", health.CheckIMAP)

	deliveryTracker := delivery.NewDeliveryTracker(0)
	certPaths := splitEnvPaths(os.Getenv("MONITOR_CERT_PATHS"))
	certWatcher := cert.NewCertWatcher(certPaths)

	return NewStatusAggregator(healthChecker, queue.GetQueueStats, deliveryTracker, certWatcher)
}

func splitEnvPaths(val string) []string {
	if strings.TrimSpace(val) == "" {
		return nil
	}
	parts := strings.Split(val, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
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

func runOnce(fetcher StatusFetcher, jsonOutput bool) int {
	return runStatusOnce(context.Background(), fetcher, jsonOutput, os.Stderr)
}

func runStatusOnce(ctx context.Context, fetcher StatusFetcher, jsonOutput bool, errOut io.Writer) int {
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
		DisplayStatus(status)
	}

	return exitCodeForStatus(status)
}

func exitCodeForStatus(status *SystemStatus) int {
	if status == nil || status.OverallStatus == "unhealthy" {
		return 1
	}
	return 0
}

func runWatchMode(fetcher StatusFetcher, interval int, jsonOutput bool) {
	if interval <= 0 {
		interval = 5
	}
	ticker := time.NewTicker(time.Duration(interval) * time.Second)
	defer ticker.Stop()

	for {
		clearTerminal()
		runOnce(fetcher, jsonOutput)
		<-ticker.C
	}
}

func clearTerminal() {
	fmt.Print("\033[H\033[2J")
}

// DisplayStatus outputs the system status in human-readable format
func DisplayStatus(status *SystemStatus) {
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
	checkCLIAlerts()
}

// DisplayStatusJSON outputs the system status as JSON
func DisplayStatusJSON(status *SystemStatus) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(status)
}

// checkCLIAlerts looks for pending alerts in the CLI alerts file
func checkCLIAlerts() {
	alertPath := os.Getenv("MONITOR_CLI_ALERT_PATH")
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
