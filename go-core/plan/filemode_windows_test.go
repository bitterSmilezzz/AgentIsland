//go:build windows

package plan

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// This file carries the Windows-only half of the privacy contract.
//
// The POSIX predicates answer from permission bits, which do not exist here:
// os.FileMode on Windows is only the read-only attribute. The DACL is the real
// answer, and these cases are the only place it is exercised against a real
// access list. They cannot run on the host that develops this build, so the
// Windows result rests on the native receipt.

// grantTo writes an ACE for the given trustee onto path, keeping the owner and
// replacing the DACL with a protected copy of what would otherwise be there.
func grantTo(t *testing.T, path, trustee string) {
	t.Helper()
	sid, err := windows.StringToSid(trustee)
	if err != nil {
		t.Fatalf("resolve %s: %v", trustee, err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	// The owner keeps full control; the trustee is granted read.
	sd, err := windows.SecurityDescriptorFromString("O:" + user.User.Sid.String() +
		"D:P(A;;FA;;;" + user.User.Sid.String() + ")(A;;FR;;;" + sid.String() + ")")
	if err != nil {
		t.Fatalf("descriptor: %v", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatal("descriptor has no DACL")
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil); err != nil {
		t.Fatalf("set dacl on %s: %v", path, err)
	}
}

// TestSettingsPrivacyRefusesAnotherTrustee pins the positive case: a grant to
// anyone other than the current user must be refused, even when the owner is
// right and the DACL is protected.
func TestSettingsPrivacyRefusesAnotherTrustee(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	// A fresh file in a temp directory inherits only the owner; it must pass.
	if !fileModeIsPrivate(info, path) {
		t.Fatal("a file only the current user can read was refused")
	}
	// "Everyone" is a well-known trustee, so no second account has to exist;
	// a skip here would hide the case on exactly the platform it belongs to.
	grantTo(t, path, "S-1-1-0")
	info, err = os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fileModeIsPrivate(info, path) {
		t.Fatal("a file granting Everyone access was accepted as private")
	}
}

// TestDirectoryPrivacyFollowsTheSameACLRule pins that a directory is judged by
// the same rule, since both predicates share privateByACL.
func TestDirectoryPrivacyFollowsTheSameACLRule(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "records")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !dirModeIsPrivate(info, dir) {
		t.Fatal("a directory only the current user can read was refused")
	}
	grantTo(t, dir, "S-1-1-0")
	info, err = os.Lstat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if dirModeIsPrivate(info, dir) {
		t.Fatal("a directory granting Everyone access was accepted as private")
	}
}

// TestDenyAceDoesNotCountAsAGrant pins the other direction: a deny entry for a
// second trustee narrows access and must not be read as a grant. Treating it as
// one would refuse a file that is in fact more restricted than the rule wants.
func TestDenyAceDoesNotCountAsAGrant(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	// Owner holds full control; Everyone is explicitly denied read.
	sd, err := windows.SecurityDescriptorFromString("O:" + user.User.Sid.String() +
		"D:P(A;;FA;;;" + user.User.Sid.String() + ")(D;;FR;;;S-1-1-0)")
	if err != nil {
		t.Fatalf("descriptor: %v", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatal("descriptor has no DACL")
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil); err != nil {
		t.Fatalf("set dacl: %v", err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !fileModeIsPrivate(info, path) {
		t.Fatal("a file whose only other entry is a deny was refused as private")
	}
}

// TestInheritedDACLIsJudgedByName pins that inheritance is not refused wholesale.
//
// The predicate deliberately does not require SE_DACL_PROTECTED: a settings file
// may sit in an ordinary project directory and inherit its grants. What matters
// is who those grants name, and GetSecurityInfo returns the inherited entries.
// This case creates a child of a directory that grants Everyone read, so the
// inherited allow names a trustee other than the current user, and the child
// must be refused on that ground — not merely because it is inherited.
func TestInheritedDACLIsJudgedByName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "project")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	grantTo(t, dir, "S-1-1-0")
	child := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(child, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(child)
	if err != nil {
		t.Fatal(err)
	}
	if fileModeIsPrivate(info, child) {
		t.Fatal("a file inheriting a grant to Everyone was accepted as private")
	}
}

// TestInheritedDACLWithOnlyAllowedTrusteesIsAccepted pins the positive half of
// inheritance. The predicate deliberately does not require a protected DACL, so
// a child that inherits only the current user's grant must still pass. Without
// this case the other inheritance test would leave it ambiguous whether
// inheritance itself was the reason for the refusal.
func TestInheritedDACLWithOnlyAllowedTrusteesIsAccepted(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "project")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Give the directory a protected DACL naming only the current user, then let
	// the child inherit it instead of copying the ACE.
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("O:" + user.User.Sid.String() +
		"D:P(A;OICI;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		t.Fatalf("descriptor: %v", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatal("descriptor has no DACL")
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil); err != nil {
		t.Fatalf("set dacl on directory: %v", err)
	}
	// A child created afterwards inherits that ACE, and the predicate must accept
	// it: inherited entries naming only the current user grant nothing to others.
	child := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(child, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(child)
	if err != nil {
		t.Fatal(err)
	}
	if !fileModeIsPrivate(info, child) {
		t.Fatal("a file inheriting only the current user's grant was refused")
	}
}
