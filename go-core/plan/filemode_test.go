package plan

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeInfo lets a test ask the platform's own predicate about a mode without
// first writing a file whose mode the filesystem might rewrite. It is never
// returned from a real stat.
type fakeInfo struct{ mode os.FileMode }

func (f fakeInfo) Name() string       { return "" }
func (f fakeInfo) Size() int64        { return 0 }
func (f fakeInfo) Mode() os.FileMode  { return f.mode }
func (f fakeInfo) ModTime() time.Time { return time.Time{} }
func (f fakeInfo) IsDir() bool        { return false }
func (f fakeInfo) Sys() any           { return nil }

// The hook binary must look launchable to the platform, and each platform
// spells that differently: POSIX asks for the execute bit, Windows for a
// launchable suffix (os.FileMode there is only ever 0444 or 0666, so an
// execute-bit check would reject every real installation).
//
// The negative case is the point: a change that simply stopped validating the
// binary would still pass every happy-path test in this package.
func TestHookBinaryMustLookLaunchable(t *testing.T) {
	dir := t.TempDir()

	// The negative case must have nothing else wrong with it: a settings file
	// the store can read, and only the binary's platform metadata disqualifying
	// it. Otherwise the refusal below would also come from an absent settings
	// file, and a change that stopped validating the binary would still pass.
	negativeConfig := filepath.Join(dir, "c0")
	if err := os.MkdirAll(negativeConfig, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(negativeConfig, "settings.json"), []byte("{\"model\":\"x\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(dir, "notes"+fixtureExtension)
	if err := os.WriteFile(plain, []byte(fixtureBinaryBytes), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewConfigStore(negativeConfig, filepath.Join(dir, "r0"), plain).Observe(); err == nil {
		t.Fatalf("a file that is not a program was accepted as the hook binary")
	}

	good := filepath.Join(dir, fixtureBinaryName)
	if err := os.WriteFile(good, []byte(fixtureBinaryBytes), 0o700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "c1")
	if err := os.MkdirAll(config, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "settings.json"), []byte("{\"model\":\"x\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := NewConfigStore(config, filepath.Join(dir, "r1"), good).Observe()
	if !platformCanCapturePlan {
		// Windows currently refuses every hook binary: which shell runs the hook
		// has not been established from Claude Code's own behaviour there, so no
		// suffix-and-quoting pair can be asserted without guessing. The refusal is
		// the recorded gap, and this asserts it is a refusal rather than a crash.
		if err == nil {
			t.Fatalf("Windows accepted a hook binary although the platform support is not established")
		}
		return
	}
	if err != nil {
		t.Fatalf("a launchable program was refused: %v", err)
	}
}

// Settings privacy is a mode question on POSIX and not a mode question at all
// on Windows, where os.FileMode carries only the read-only attribute (0444) or
// nothing (0666) and 0666 always contains 0o022. The two branches therefore
// assert different real contracts; neither is allowed to skip, because the
// platform criterion for this project is that a native log carries no SKIP.
func TestSettingsPrivacyMatchesThePlatformContract(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config")
	if err := os.MkdirAll(config, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(config, "settings.json")
	if err := os.WriteFile(path, []byte("{\"model\":\"x\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o646); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	widened := info.Mode().Perm()
	// The binary must exist and look launchable, or Observe fails before it ever
	// reaches the settings file and both branches below assert nothing.
	binary := filepath.Join(dir, fixtureBinaryName)
	if err := os.WriteFile(binary, []byte(fixtureBinaryBytes), 0o700); err != nil {
		t.Fatal(err)
	}
	store := NewConfigStore(config, filepath.Join(dir, "records"), binary)
	_, observeErr := store.Observe()

	if platformReportsPosixModes {
		// POSIX: the permission bits are the enforcement, so a group- or
		// other-readable file must be refused. Assert the widening actually
		// landed first, otherwise the refusal below could come from anything.
		if widened&0o022 == 0 {
			t.Fatalf("chmod did not widen the file: mode is %v", widened)
		}
		if observeErr == nil {
			t.Fatalf("a settings file readable by others was accepted (mode %v)", widened)
		}
		return
	}

	// Windows: modes carry no group/other meaning, so this path cannot be
	// enforced from permission bits at all. Assert what is actually true here
	// and record the gap in GW-11 instead of pretending the check exists.
	if observeErr != nil {
		t.Fatalf("Windows reported a privacy verdict from mode bits it cannot express: %v", observeErr)
	}
}
