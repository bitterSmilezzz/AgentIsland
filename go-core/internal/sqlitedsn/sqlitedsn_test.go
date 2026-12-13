package sqlitedsn

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWindowsDrivePathBecomesAUriPath(t *testing.T) {
	got, err := File(`C:\Users\runner\AppData\Local\Temp\x.sqlite`, "mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	want := "file:///C:/Users/runner/AppData/Local/Temp/x.sqlite?mode=ro"
	if got != want {
		t.Fatalf("dsn: got %q, want %q", got, want)
	}
	// The bug being fixed: the drive letter must never reach the authority.
	if strings.HasPrefix(got, "file://C:") || strings.Contains(got, "%5C") {
		t.Fatalf("dsn keeps a Windows authority or escaped separators: %q", got)
	}
}

func TestForwardSlashDrivePathBecomesAUriPath(t *testing.T) {
	got, err := File("C:/Users/runner/x.sqlite", "")
	if err != nil {
		t.Fatal(err)
	}
	if got != "file:///C:/Users/runner/x.sqlite" {
		t.Fatalf("dsn: %q", got)
	}
}

// The assertion must hold on every platform: /tmp is not an absolute path
// on Windows, where filepath.Abs resolves it against the current drive, so a
// literal "file:///tmp/..." expectation would only be true on a POSIX host.
func TestPosixPathKeepsTheShapeWithoutAnAuthority(t *testing.T) {
	got, err := File("/tmp/plain.sqlite", "mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "file:///") {
		t.Fatalf("dsn has no uri path: %q", got)
	}
	if !strings.HasSuffix(got, "/plain.sqlite?mode=ro") {
		t.Fatalf("dsn lost the file name or query: %q", got)
	}
	// file://<authority>/ would put a host name where the drive letter used
	// to sit; the third slash is what keeps it out.
	after := strings.TrimPrefix(got, "file://")
	if after[0] != '/' {
		t.Fatalf("dsn carries an authority: %q", got)
	}
}

// A relative path must not slip past the drive rewrite after filepath.Abs
// turns it into a drive path on Windows.
func TestRelativePathIsAbsolutisedBeforeRewriting(t *testing.T) {
	got, err := File("db/x.sqlite", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "file:///") {
		t.Fatalf("dsn is not an absolute uri path: %q", got)
	}
	if !strings.HasSuffix(got, "/db/x.sqlite") {
		t.Fatalf("dsn lost the requested file: %q", got)
	}
}

func TestUncPathIsRefusedNotSilentlyMangled(t *testing.T) {
	for _, path := range []string{`\\server\share\x.sqlite`, `\\?\C:\x.sqlite`} {
		if _, err := File(path, ""); !errors.Is(err, ErrUnsupportedPath) {
			t.Fatalf("unc %q: err %v, want ErrUnsupportedPath", path, err)
		}
	}
}

// A POSIX name may contain ':' and backslashes; it must stay untouched.
//
// This is a POSIX-only claim, and the guard says so. On Windows there is no such
// name: "a:b" is read as drive "a:" plus the rest, so filepath.Join and Abs treat
// the colon as a drive separator and the DSN legitimately becomes
// /C:/Users/.../a:b/c.sqlite. Asserting the POSIX shape there made the Windows
// job fail the moment this case was added -- the same mistake the file's header
// warns about for "/tmp" (an absolute path on POSIX, drive-relative on Windows).
func TestColonAndBackslashInPosixNameArePreserved(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a ':' in a Windows path is a drive separator, not a file-name character")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "a:b\\c.sqlite")
	got, err := File(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "file:///a") {
		t.Fatalf("dsn rewrote a posix name: %q", got)
	}
	// The name itself has to survive whole: the colon stays, the backslash is
	// escaped as part of the URI path. Checking only "it was not rewritten"
	// passed even when hasDrivePrefix answered true for every path — the rewritten
	// form happened not to contain the probe string either.
	if !strings.HasSuffix(got, "/a:b%5Cc.sqlite") {
		t.Fatalf("dsn lost or mangled the posix name: %q", got)
	}
}

// The Dim fixture deliberately uses '#', '%' and '?' in the file name.
func TestReservedCharactersAreEscaped(t *testing.T) {
	dir := t.TempDir()
	got, err := File(filepath.Join(dir, "dim #%?.sqlite"), "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "#") || strings.Contains(got, "?") {
		t.Fatalf("dsn left a fragment or query delimiter unescaped: %q", got)
	}
}
