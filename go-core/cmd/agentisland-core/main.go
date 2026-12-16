package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"time"

	"agentisland.local/core/internal/schedule"
	"agentisland.local/core/internal/wirejson"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	// gateway serve is the B1 loopback HTTP entry point.
	if len(args) >= 2 && args[0] == "gateway" && args[1] == "serve" {
		return runGatewayServe(args[2:])
	}
	// gateway bill reports what the ledger recorded, priced by the config.
	if len(args) >= 2 && args[0] == "gateway" && args[1] == "bill" {
		return runGatewayBill(args[2:])
	}
	// gateway stats aggregates the ledger: percentiles, error rate, classes.
	if len(args) >= 2 && args[0] == "gateway" && args[1] == "stats" {
		return runGatewayStats(args[2:])
	}
	// gateway config is the surface for the config itself: validate, preview a
	// candidate, publish one (only with an explicit --apply) and read the change
	// trail.
	if len(args) >= 2 && args[0] == "gateway" && args[1] == "config" {
		return runGatewayConfig(args[2:])
	}
	// gateway export pushes the request-side readings to an OTLP endpoint.
	if len(args) >= 2 && args[0] == "gateway" && args[1] == "export" {
		return runGatewayExport(args[2:])
	}
	// memory is the TASK-10 persistent memory surface: topic-scoped notes.
	if len(args) >= 1 && args[0] == "memory" {
		return runMemory(args[1:])
	}
	// gateway redact-preview shows what an outbound request would carry after
	// the redaction plane rewrites it (SEC-02 preview).
	if len(args) >= 2 && args[0] == "gateway" && args[1] == "redact-preview" {
		return runGatewayRedactPreview(args[2:])
	}
	// gateway cache reports what the exact-answer cache avoided.
	if len(args) >= 2 && args[0] == "gateway" && args[1] == "cache" {
		return runGatewayCache(args[2:])
	}
	// gateway alert evaluates thresholds and reports what would be sent.
	if len(args) >= 2 && args[0] == "gateway" && args[1] == "alert" {
		return runGatewayAlert(args[2:])
	}
	// gateway query reads the request log: filter by time, model, upstream,
	// status, error class or measured duration; JSON in journal order.
	if len(args) >= 2 && args[0] == "gateway" && args[1] == "query" {
		return runGatewayQuery(args[2:])
	}
	flags := flag.NewFlagSet("agentisland-core", flag.ContinueOnError)
	snapshot := flags.Bool("schedule-snapshot", false, "read a schedule snapshot")
	daemon := flags.Bool("schedule-daemon", false, "run the resident scheduler")
	path := flags.String("schedule-store", "", "explicit path to a version 1 schedule store")
	taskCommands := flags.String("task-commands", "", "opt-in explicit task command table for the scheduled task executor")
	nowMS := time.Now().UnixMilli()
	flags.Func("now", "reference time in Unix milliseconds", func(value string) error {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmt.Errorf("--now 不是整数")
		}
		nowMS = parsed
		return nil
	})
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *daemon && *snapshot {
		fmt.Fprintln(os.Stderr, "choose either --schedule-snapshot or --schedule-daemon")
		return 2
	}
	if *daemon {
		if *path == "" || flags.NArg() != 0 {
			fmt.Fprintln(os.Stderr, "usage: agentisland-core --schedule-daemon --schedule-store <path>")
			return 2
		}
		return runDaemon(*path, nowMS, *taskCommands)
	}
	if !*snapshot || *path == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: agentisland-core --schedule-snapshot --schedule-store <path> [--now <ms>]")
		return 2
	}
	view, err := schedule.ReadSnapshot(*path, nowMS, time.Local)
	if err != nil {
		if writeErr := printJSON(map[string]any{"error": err.Error(), "schema": 1}); writeErr != nil {
			fmt.Fprintln(os.Stderr, writeErr)
		}
		return 2
	}
	if err := printJSON(view); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	return 0
}

func printJSON(value any) error {
	data, err := wirejson.Encode(value, "")
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(data)
	return err
}
