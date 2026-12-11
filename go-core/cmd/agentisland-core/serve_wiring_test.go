package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The gateway takes its credential resolver as a parameter. Every existing test
// passes a stand-in, which is right for testing the server but leaves the
// production wiring unwatched: someone could change serve.go to pass a stub and
// every test would still pass while the real binary stopped resolving
// credentials — the same shape as a handler that was never registered.
//
// This test reads the production source and pins the argument, the way
// gateway/capability_test.go pins the dispatch table.
func TestServeWiresTheRealCredentialResolver(t *testing.T) {
	source, err := os.ReadFile(filepath.Join(".", "serve.go"))
	if err != nil {
		t.Fatalf("read serve.go: %v", err)
	}
	text := string(source)
	// The exact call, not a substring: server.New(cfg, journal, credential.Resolve).
	const want = "server.New(cfg, journal, credential.Resolve)"
	if !strings.Contains(text, want) {
		t.Fatalf("serve.go must pass credential.Resolve to server.New; got no %q", want)
	}
	// And the redaction mapping key must come from the same resolver: a second
	// stub path here would mean one of the two readers bypasses the backend.
	if !strings.Contains(text, "credential.Resolve(cfg.Redaction.MappingRef)") {
		t.Fatalf("the redaction mapping key must be resolved through credential.Resolve")
	}
}
