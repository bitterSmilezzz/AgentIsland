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
	t.Logf("1. UTF16PtrFromString err=%v", err)
	handle, err := windows.CreateFile(pathPtr, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	t.Logf("2. CreateFile err=%v handle=%v", err, handle)
	if err == nil {
		defer windows.CloseHandle(handle)
	}
	user, tokErr := windows.GetCurrentProcessToken().GetTokenUser()
	sidText := "<nil>"
	if tokErr == nil && user.User.Sid != nil {
		sidText = user.User.Sid.String()
	}
	t.Logf("3. token user err=%v sid=%s", tokErr, sidText)
	if err != nil || tokErr != nil {
		t.Fatalf("a file the current user just wrote was refused: an early step failed")
	}
	sd, secErr := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	t.Logf("4. GetSecurityInfo err=%v sd_nil=%v", secErr, sd == nil)
	if secErr != nil || sd == nil {
		t.Fatalf("a file the current user just wrote was refused: GetSecurityInfo failed")
	}
	owner, _, ownerErr := sd.Owner()
	ownerText := "<nil>"
	if owner != nil {
		ownerText = owner.String()
	}
	same := owner != nil && owner.Equals(user.User.Sid)
	t.Logf("5. owner err=%v owner=%s equals_current_user=%v", ownerErr, ownerText, same)
	if !same {
		t.Fatalf("a file the current user just wrote was refused: owner mismatch")
	}
	control, _, controlErr := sd.Control()
	t.Logf("6. control err=%v bits=0x%x protected=%v", controlErr, control,
		control&windows.SE_DACL_PROTECTED != 0)
	dacl, _, daclErr := sd.DACL()
	if daclErr != nil || dacl == nil {
		t.Fatalf("a file the current user just wrote was refused: no DACL (err=%v)", daclErr)
	}
	t.Logf("7. DACL ace_count=%d", dacl.AceCount)
	for index := uint32(0); index < uint32(dacl.AceCount); index++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, index, &ace); err != nil {
			t.Logf("   ace[%d] GetAce err=%v", index, err)
			continue
		}
		sid := interfaceSID(&ace.SidStart)
		t.Logf("   ace[%d] type=%d flags=0x%x sid=%s current=%v trustee=%v",
			index, ace.Header.AceType, ace.Header.AceFlags, sid.String(),
			sid.Equals(user.User.Sid), systemTrustee(sid))
	}
	if !privateByACL(path) {
		t.Fatalf("privateByACL refused a file the current user just created in a fresh temp directory")
	}
}

func interfaceSID(start *uint32) *windows.SID {
	return (*windows.SID)(unsafe.Pointer(start))
}
