package skillspackage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestScanRefusesCredentialFiles pins the one rule that keeps a skill package from
// carrying credentials into an exchange.
//
// Why this needed a test: credentialName existed with five names and was wired into
// walk(), but nothing in the package asserted it. Deleting the branch, or dropping
// one name from the switch, changed no test result — the refusal was only visible in
// the source. That is exactly the shape of a rule that quietly disappears during a
// refactor.
func TestScanRefusesCredentialFiles(t *testing.T) {
	if !platformGate(t) {
		return
	}
	for _, name := range []string{"auth.json", "credentials.json", "credentials", "id_rsa", "id_ed25519"} {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "SKILL.md"), []byte("# skill\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte("secret-looking"), 0o600); err != nil {
			t.Fatal(err)
		}
	 _, err := Scan(root)
		if err == nil {
			t.Fatalf("%s must not be copied into a skill package", name)
		}
		if !strings.Contains(err.Error(), "凭据") {
			t.Fatalf("%s: refusal must name the reason, got %v", name, err)
		}
	}

	// The negative control: the same shape without a credential file must scan, or
	// the loop above would pass simply because every scan fails.
	clean := t.TempDir()
	if err := os.WriteFile(filepath.Join(clean, "SKILL.md"), []byte("# skill\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Scan(clean); err != nil {
		t.Fatalf("a package without credentials must scan: %v", err)
	}
}

// TestScanRefusesHiddenFilesToo keeps the companion rule in the same assertion:
// a dotfile is refused for the same reason (a package is copied wholesale, so a
// hidden file travels with it).
func TestScanRefusesHiddenFilesToo(t *testing.T) {
	if !platformGate(t) {
		return
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "SKILL.md"), []byte("# skill\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("X=1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Scan(root); err == nil {
		t.Fatal("a hidden file must not be copied into a skill package")
	}
}
