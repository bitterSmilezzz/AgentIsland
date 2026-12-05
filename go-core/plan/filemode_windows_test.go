//go:build windows

package plan

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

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
	// OICI on both entries: object-inherit and container-inherit, so a child created
	// under this path actually receives the ACE. Without them the child keeps its
	// own DACL and the inheritance cases would assert nothing about inheritance.
	sd, err := windows.SecurityDescriptorFromString("O:" + user.User.Sid.String() +
		"D:P(A;OICI;FA;;;" + user.User.Sid.String() + ")(A;OICI;FR;;;" + sid.String() + ")")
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
	if err := atomicWrite(path, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	// The staged write supplies the current user as the owner.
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
	if err := mkdirPrivate(dir); err != nil {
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
	if err := atomicWrite(path, []byte("{}")); err != nil {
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
	if err := mkdirPrivate(dir); err != nil {
		t.Fatal(err)
	}
	grantTo(t, dir, "S-1-1-0")
	child := filepath.Join(dir, "settings.json")
	writeInheritedFixture(t, child)
	// The child must actually carry the inherited ACE, otherwise this case would
	// pass on a child that simply has its own DACL and prove nothing about
	// inheritance.
	if !daclNamesTrustee(t, child, "S-1-1-0") {
		t.Fatal("the child did not inherit the Everyone ACE; the case would be vacuous")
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
	if err := mkdirPrivate(dir); err != nil {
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
	writeInheritedFixture(t, child)
	info, err := os.Lstat(child)
	if err != nil {
		t.Fatal(err)
	}
	if !fileModeIsPrivate(info, child) {
		t.Fatal("a file inheriting only the current user's grant was refused")
	}
}

// writeInheritedFixture controls the owner while retaining the directory's inherited DACL.
func writeInheritedFixture(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION, user.User.Sid, nil, nil, nil); err != nil {
		t.Fatalf("set fixture owner: %v", err)
	}
}

// TestACETypeClassificationCoversEveryValue pins the classification against the
// whole ACE type range, not just the two constants x/sys/windows exports.
//
// The risk this catches is a wrong subset: 8 looks like a deny but is
// audit-object, 10 is deny-callback, and 12 is the deny-callback-object that a
// deny-only list would miss. Every value in the range is asserted.
func TestACETypeClassificationCoversEveryValue(t *testing.T) {
	cases := []struct {
		value uint8
		class int
	}{
		{0, aceAllowsAccess},
		{1, aceDeniesOrAudits},
		{2, aceDeniesOrAudits},
		{3, aceDeniesOrAudits},
		{4, aceUnreadableGrant},
		{5, aceUnreadableGrant},
		{6, aceDeniesOrAudits},
		{7, aceDeniesOrAudits},
		{8, aceDeniesOrAudits},
		{9, aceUnreadableGrant},
		{10, aceDeniesOrAudits},
		{11, aceUnreadableGrant},
		{12, aceDeniesOrAudits},
		{13, aceDeniesOrAudits},
		{14, aceDeniesOrAudits},
		{15, aceDeniesOrAudits},
		{16, aceDeniesOrAudits},
		{17, aceDeniesOrAudits},
		{18, aceDeniesOrAudits},
		{19, aceDeniesOrAudits},
	}
	for _, c := range cases {
		if got := aceTypeClass(c.value); got != c.class {
			t.Fatalf("aceTypeClass(%d) = %d, want %d", c.value, got, c.class)
		}
	}
}

// daclNamesTrustee reports whether the DACL on path contains an allow entry for
// the given SID. It is the guard the inheritance cases need: without it a case
// could pass on an object that never inherited anything.
func daclNamesTrustee(t *testing.T, path, trustee string) bool {
	t.Helper()
	sid, err := windows.StringToSid(trustee)
	if err != nil {
		t.Fatalf("resolve %s: %v", trustee, err)
	}
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(pathPtr, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer windows.CloseHandle(handle)
	sd, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("security info: %v", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatalf("dacl: %v", err)
	}
	for index := uint32(0); index < uint32(dacl.AceCount); index++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, index, &ace); err != nil {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}
		if (*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(sid) {
			return true
		}
	}
	return false
}
