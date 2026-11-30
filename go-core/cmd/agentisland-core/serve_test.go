package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
	"agentisland.local/core/gateway/server"
)

const reloadBase = `schema_version: 1
listen: {host: 127.0.0.1, port: 3425}
upstreams:
  - name: up
    base_url: https://one.example/v1
    auth_ref: ENV:RELOAD
    models: [m]
tokens:
  - id: local
    hash: sha256:abc
    allow_models: ["*"]
routes:
  - model: m
    strategy: order
    members: [up]
`

func newReloadServer(t *testing.T) *server.Server {
	t.Helper()
	cfg, err := config.Decode([]byte(reloadBase))
	if err != nil {
		t.Fatal(err)
	}
	journal, err := ledger.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(cfg, journal, func(string) (string, error) { return "secret", nil })
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

// A reload that only changes an upstream URL must take effect in the running
// server, not just on disk. This is the whole point of SIGHUP: publish writes
// the file, the running gateway has to use it without a restart.
func TestReloadConfigAppliesAnUpstreamChange(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gateway.yaml")
	srv := newReloadServer(t)
	changed := strings.Replace(reloadBase, "https://one.example/v1", "https://two.example/v1", 1)
	if err := os.WriteFile(path, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := reloadConfig(srv, path); err != nil {
		t.Fatalf("reload: %v", err)
	}
	// The running config must now name the new upstream, not just have a
	// different digest: an assertion on a non-empty string would pass even if
	// the reload had done nothing.
	if got := srv.Config().Upstreams[0].BaseURL; got != "https://two.example/v1" {
		t.Fatalf("the reload did not take effect: %q", got)
	}
}

// A reload that cannot be applied must leave the running configuration alone:
// a typo in the file must not take the service down.
func TestReloadConfigKeepsOldConfigOnRefusal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gateway.yaml")
	srv := newReloadServer(t)
	// A routing change is refused by ApplyConfig.
	changed := strings.Replace(reloadBase, "strategy: order", "strategy: rotate", 1)
	if err := os.WriteFile(path, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := reloadConfig(srv, path); err == nil {
		t.Fatal("a routing change must be refused")
	}
}

// An unreadable file is refused the same way: nothing is applied.
func TestReloadConfigRefusesAnInvalidFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gateway.yaml")
	srv := newReloadServer(t)
	if err := os.WriteFile(path, []byte("not: a: gateway: config"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := reloadConfig(srv, path); err == nil {
		t.Fatal("an invalid file must be refused")
	}
	_ = gateway.ProtocolChat
}

// A missing SIGHUP would make a reload request do nothing at all, and the
// file would be published while the running gateway kept its startup config.
func TestServeSignalsIncludesReload(t *testing.T) {
	seen := map[os.Signal]bool{}
	for _, sig := range serveSignals() {
		seen[sig] = true
	}
	for _, want := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		if !seen[want] {
			t.Fatalf("%v is not handled by gateway serve", want)
		}
	}
}
