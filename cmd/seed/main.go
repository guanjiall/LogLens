package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/guanjiall/LogLens/internal/seed"
)

func main() {
	var (
		vlURL       = flag.String("url", envString("VICTORIALOGS_URL", "http://victorialogs:9428"), "VictoriaLogs base URL (internal network)")
		count       = flag.Int("count", envInt("SEED_COUNT", 300), "Number of synthetic log entries to generate")
		hours       = flag.Int("hours", envInt("SEED_HOURS", 24), "Time window in hours across which timestamps are spread")
		randomSeed  = flag.Int64("seed", envInt64("SEED_RANDOM_SEED", 42), "Deterministic PRNG seed")
		waitTimeout = flag.Duration("wait-timeout", 30*time.Second, "Timeout waiting for VictoriaLogs /health")
		dryRun      = flag.Bool("dry-run", false, "Print generated JSON-line logs to stdout instead of ingesting")
	)
	flag.Parse()

	entries := seed.Generate(seed.Options{
		Count:      *count,
		Hours:      *hours,
		RandomSeed: *randomSeed,
		Now:        time.Now().UTC(),
	})

	if *dryRun {
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		for _, entry := range entries {
			if err := enc.Encode(entry); err != nil {
				fmt.Fprintf(os.Stderr, "encode error: %v\n", err)
				os.Exit(1)
			}
		}
		fmt.Fprintf(os.Stderr, "Generated %d synthetic log entries (stream fields: %s)\n", len(entries), strings.Join(seed.StreamFields, ","))
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), *waitTimeout+60*time.Second)
	defer cancel()

	client := seed.NewClient(*vlURL)
	if err := client.WaitReady(ctx, *waitTimeout); err != nil {
		fmt.Fprintf(os.Stderr, "VictoriaLogs readiness check failed: %v\n", err)
		os.Exit(1)
	}

	sent, err := client.Ingest(ctx, entries)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to ingest synthetic logs (sent %d/%d): %v\n", sent, len(entries), err)
		os.Exit(1)
	}

	ingestURL, _ := client.IngestURL()
	fmt.Printf("Successfully ingested %d synthetic log entries into %s\n", sent, ingestURL)
}

func envString(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if parsed, err := strconv.Atoi(v); err == nil {
			return parsed
		}
	}
	return fallback
}

func envInt64(key string, fallback int64) int64 {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if parsed, err := strconv.ParseInt(v, 10, 64); err == nil {
			return parsed
		}
	}
	return fallback
}
