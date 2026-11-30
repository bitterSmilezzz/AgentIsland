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
// exitAnotherInstance is the code a second serve on the same state directory
// exits with. It is distinct from the usage and load failures above because the
// operator's next action is different: not "fix the command" or "fix the
// config", but "there is already one running".
const exitAnotherInstance = 3

// acquireServeLock takes the single-instance lock for a state directory.
//
// It is a named function rather than two lines inside runGatewayServe because
// the lock is what makes several remaining design questions moot: with one
// serving process per state directory, a budget check cannot race another
// process's spend, and a reservation held in memory is the only reservation
// there is. Those conclusions rest on this lock, so it has to be testable
// without starting a server.
func acquireServeLock(stateDir string) (*gatewaylock.Lock, error) {
	return gatewaylock.Acquire(filepath.Join(stateDir, "gateway.lock"))
}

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
	lock, err := acquireServeLock(*stateDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitAnotherInstance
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
	signal.Notify(sigCh, serveSignals()...)
	done := make(chan error, 1)
	go func() {
		fmt.Fprintf(os.Stderr, "gateway: listening on %s\n", addr)
		done <- srv.Serve()
	}()
	for {
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, server.ErrServerClosed) {
				fmt.Fprintln(os.Stderr, "gateway:", err)
				return 1
			}
			return 0
		case sig := <-sigCh:
			if sig == syscall.SIGHUP {
				// A failed reload keeps the running configuration and says so. The
				// alternative — stopping the server on a bad file — would turn a
				// typo into an outage.
				if err := reloadConfig(srv, *configPath); err != nil {
					fmt.Fprintf(os.Stderr, "gateway: reload refused, still serving the previous config: %v\n", err)
					continue
				}
				fmt.Fprintln(os.Stderr, "gateway: configuration reloaded")
				continue
			}
			return stopServer(srv, done, sig)
		}
	}
}

// serveSignals is the signal set gateway serve handles. SIGHUP reloads the
// configuration; SIGINT and SIGTERM stop the server. It is a named list so a
// test can assert HUP is present — a missing entry would silently turn a
// reload request into "nothing happens".
func serveSignals() []os.Signal {
	return []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP}
}

// reloadConfig reads the file again and applies it to the running server.
// A routing or member change is refused by ApplyConfig, which is why the
// message names what is still being served rather than only the error.
func reloadConfig(srv *server.Server, path string) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	return srv.ApplyConfig(cfg)
}

// stopServer drains and reports the exit code for a terminating signal.
func stopServer(srv *server.Server, done chan error, sig os.Signal) int {
	fmt.Fprintf(os.Stderr, "gateway: shutting down on %v (drain up to 30s)\n", sig)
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
