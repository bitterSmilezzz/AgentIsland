//go:build windows

package plan

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestPrivateByACLReportsWhichStepFails is a diagnostic, not a contract case:
// it prints the verdict of every precondition privateByACL relies on, so a
// native receipt says which step refused an ordinary file instead of leaving
// the cause to inference. It fails only when an ordinary file is refused, which
// is the defect it exists to explain.
func TestPrivateByACLReportsWhichStepFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatalf("encode path: %v", err)
	}
	handle, err := windows.CreateFile(pathPtr, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer windows.CloseHandle(handle)
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("read token user: %v", err)
	}
	sd, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("read fixture security descriptor: %v", err)
	}
	owner, _, ownerErr := sd.Owner()
	t.Logf("owner class=%s error=%v", aclSIDClass(owner, user.User.Sid), ownerErr)
	control, _, controlErr := sd.Control()
	t.Logf("DACL protected=%v error=%v", control&windows.SE_DACL_PROTECTED != 0, controlErr)
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatalf("missing fixture DACL: %v", err)
	}
	t.Logf("DACL ACE count=%d", dacl.AceCount)
	for index := uint32(0); index < uint32(dacl.AceCount); index++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, index, &ace); err != nil {
			t.Errorf("read ACE %d: %v", index, err)
			continue
		}
		trustee := "unparsed"
		if ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE {
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			trustee = aclSIDClass(sid, user.User.Sid)
		}
		t.Logf("ACE %d type=%d flags=%#x trustee=%s", index, ace.Header.AceType, ace.Header.AceFlags, trustee)
	}
	if ownerErr == nil && owner != nil && !owner.Equals(user.User.Sid) && privateByACL(path) {
		t.Fatal("a fixture with a different owner was accepted")
	}
	owned := filepath.Join(t.TempDir(), "owner-only.json")
	if err := atomicWrite(owned, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if !privateByACL(owned) {
		t.Fatal("the file published with an explicit owner was refused")
	}
}

// aclSIDClass reports a category without logging account identifiers.
func aclSIDClass(sid, user *windows.SID) string {
	switch {
	case sid == nil:
		return "missing"
	case sid.Equals(user):
		return "current-user"
	case sid.IsWellKnown(windows.WinBuiltinAdministratorsSid):
		return "builtin-administrators"
	case sid.IsWellKnown(windows.WinLocalSystemSid):
		return "local-system"
	case sid.IsWellKnown(windows.WinWorldSid):
		return "everyone"
	default:
		return "other"
	}
}
