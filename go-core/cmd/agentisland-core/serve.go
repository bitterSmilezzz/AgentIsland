package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/credential"
	"agentisland.local/core/gateway/gatewaylock"
	"agentisland.local/core/gateway/ledger"
	"agentisland.local/core/gateway/server"
)

// runGatewayServe is the B1 CLI entry: agentisland-core gateway serve
// --config <file> --state-dir <dir>.
func runGatewayServe(args []string) int {
	flags := flag.NewFlagSet("gateway serve", flag.ContinueOnError)
	configPath := flags.String("config", "", "path to gateway config.yaml")
	stateDir := flags.String("state-dir", "", "state directory for ledger and instance lock")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *configPath == "" || *stateDir == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: agentisland-core gateway serve --config <file> --state-dir <dir>")
		return 2
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 2
	}
	if err := os.MkdirAll(*stateDir, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 2
	}
	lock, err := gatewaylock.Acquire(filepath.Join(*stateDir, "gateway.lock"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	defer lock.Release()
	journal, err := ledger.New(filepath.Join(*stateDir, "ledger"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 2
	}
	entries, err := journal.Reconcile()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway: ledger reconcile:", err)
		return 2
	}
	incomplete := 0
	for _, e := range entries {
		if e.Status == ledger.StatusInterrupted {
			incomplete++
		}
	}
	fmt.Fprintf(os.Stderr, "gateway: ledger loaded: %d records, %d incomplete\n", len(entries), incomplete)
	if err := journal.Enforce(time.Now()); err != nil {
		fmt.Fprintln(os.Stderr, "gateway: ledger enforce:", err)
		return 2
	}
	srv, err := server.New(cfg, journal, credential.Resolve)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 2
	}
	// The mapping that makes a reply restorable is sealed under this key. A
	// configured reference that cannot be resolved is a refusal, not a
	// fallback: storing originals in clear would undo the redaction.
	if cfg.Redaction.Enabled && cfg.Redaction.MappingRef != "" {
		key, err := credential.Resolve(cfg.Redaction.MappingRef)
		if err != nil || key == "" {
			fmt.Fprintln(os.Stderr, "gateway: redaction mapping key is unavailable")
			return 2
		}
		if err := srv.UseRedactionStore(*stateDir, []byte(key)); err != nil {
			fmt.Fprintln(os.Stderr, "gateway:", err)
			return 2
		}
	}
	addr := fmt.Sprintf("%s:%d", cfg.Listen.Host, cfg.Listen.Port)
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	done := make(chan error, 1)
	go func() {
		fmt.Fprintf(os.Stderr, "gateway: listening on %s\n", addr)
		done <- srv.Serve()
	}()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, server.ErrServerClosed) {
			fmt.Fprintln(os.Stderr, "gateway:", err)
			return 1
		}
		return 0
	case <-sigCh:
		fmt.Fprintln(os.Stderr, "gateway: shutting down (drain up to 30s)")
		if err := srv.Shutdown(); err != nil {
			fmt.Fprintln(os.Stderr, "gateway: shutdown:", err)
			return 1
		}
		if err := <-done; err != nil && !errors.Is(err, server.ErrServerClosed) {
			fmt.Fprintln(os.Stderr, "gateway:", err)
			return 1
		}
		return 0
	}
}
