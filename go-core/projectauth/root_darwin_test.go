package projectauth

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestCaptureRootUsesRustMacOSIdentity(t *testing.T) {
	root := t.TempDir()
	identity, err := CaptureRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(canonical)
	if err != nil {
		t.Fatal(err)
	}
	stat := info.Sys().(*syscall.Stat_t)
	if identity.CanonicalPath != canonical || identity.Platform != "macos" || identity.VolumeID != uint64(stat.Dev) || binary.BigEndian.Uint64(identity.FileID[:8]) != stat.Ino || binary.BigEndian.Uint64(identity.FileID[8:]) != 0 {
		t.Fatalf("incompatible macOS directory identity: %+v", identity)
	}
	if err := identity.VerifyCurrent(); err != nil {
		t.Fatal(err)
	}
}

func TestProjectRootRefusesLinksAndReplacements(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	identity, err := CaptureRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "symlink")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if _, err := CaptureRoot(link); err != ErrRootSymlink {
		t.Fatalf("link accepted: %v", err)
	}
	if err := os.Rename(root, root+"-moved"); err != nil {
		t.Fatal(err)
	}
	if err := identity.VerifyCurrent(); err != ErrRootMissing {
		t.Fatalf("missing directory accepted: %v", err)
	}
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := identity.VerifyCurrent(); err != ErrRootChanged {
		t.Fatalf("replacement directory accepted: %v", err)
	}
}
