package installed

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScanBundlesAndUnreadableEvidence(t *testing.T) {
	dir := t.TempDir()
	app := filepath.Join(dir, "Codex.app", "Contents")
	if err := os.MkdirAll(app, 0o700); err != nil {
		t.Fatal(err)
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?><plist><dict><key>CFBundleIdentifier</key><string>com.openai.codex</string></dict></plist>`
	if err := os.WriteFile(filepath.Join(app, "Info.plist"), []byte(plist), 0o600); err != nil {
		t.Fatal(err)
	}
	ids, canProve := ScanBundles([]string{dir})
	if !ids["com.openai.codex"] || !canProve {
		t.Fatalf("ids=%v canProve=%v", ids, canProve)
	}
	binary := filepath.Join(dir, "Other.app", "Contents")
	if err := os.MkdirAll(binary, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binary, "Info.plist"), []byte("bplist00"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, canProve = ScanBundles([]string{dir})
	if canProve {
		t.Fatal("binary plist must remove negative evidence")
	}
}

func TestIsInstalledSemantics(t *testing.T) {
	cache := &Apps{CLIs: map[string]bool{"codex": true}, Bundles: map[string]bool{}, CanProveAbsence: true, Warmed: true}
	value := cache.IsInstalled([]string{"com.openai.codex"}, []string{"codex"})
	if value == nil || !*value {
		t.Fatal("cli hit")
	}
	cache.CanProveAbsence = false
	if value := cache.IsInstalled([]string{"com.openai.codex"}, nil); value != nil {
		t.Fatal("unreadable bundles must stay unknown")
	}
	if value := cache.IsInstalled(nil, []string{"absent"}); value == nil || *value {
		t.Fatal("negative evidence")
	}
}
