package uiassets

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"
)

// TestEveryInvokeHasBackingCommand mirrors the Rust guard: every statically
// invoked command must be routed by this bridge or listed as a known gap.
func TestEveryInvokeHasBackingCommand(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller unavailable")
	}
	root := filepath.Join(filepath.Dir(file), "..", "..", "..")
	files, err := filepath.Glob(filepath.Join(root, "app", "ui", "js", "*.js"))
	if err != nil || len(files) == 0 {
		t.Fatalf("ui files: %v (%d)", err, len(files))
	}
	invoked := map[string]bool{}
	pattern := regexp.MustCompile("invoke[ \t]*\\([ \t]*'([a-z0-9_]+)'")
	for _, path := range files {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range pattern.FindAllStringSubmatch(string(body), -1) {
			invoked[match[1]] = true
		}
	}
	if len(invoked) < 20 {
		t.Fatalf("suspiciously few invokes: %d", len(invoked))
	}
	backed := map[string]bool{}
	goFiles := []string{"ui.go", "layout_page.go", "motion_probe.go", "navigate.go", "notify.go"}
	casePattern := regexp.MustCompile(`case ((?:"[a-z0-9_]+"\s*,\s*)*"[a-z0-9_]+")\s*:`)
	namePattern := regexp.MustCompile("\"([a-z0-9_]+)\"")
	for _, name := range goFiles {
		body, err := os.ReadFile(filepath.Join(filepath.Dir(file), name))
		if err != nil {
			t.Fatal(err)
		}
		for _, caseMatch := range casePattern.FindAllStringSubmatch(string(body), -1) {
			for _, nameMatch := range namePattern.FindAllStringSubmatch(caseMatch[1], -1) {
				backed[nameMatch[1]] = true
			}
		}
	}
	for command := range invoked {
		if !backed[command] {
			t.Fatalf("invoke %s has no backing command", command)
		}
	}
}
