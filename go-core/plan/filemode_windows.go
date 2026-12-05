//go:build windows

package plan

import (
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// executableExtensions mirrors the suffixes Windows treats as launchable.
// PATHEXT is user-configurable, so this is the built-in default set rather
// than a read of the environment: the check exists to reject a path that is
// not a program at all, not to mirror one machine's shell configuration.
var executableExtensions = []string{".exe", ".com", ".bat", ".cmd", ".ps1"}

// binaryIsExecutable cannot use permission bits on Windows: os.FileMode there
// carries only 0444 or 0666, never 0111, so `Mode()&0o111 != 0` is always
// false and every configuration plan would report an invalid hook command.
// The platform's actual notion of executable is the file extension, checked
// by hookBinaryHasExecutableExtension on the caller's path.
func binaryIsExecutable(info os.FileInfo) bool {
	return info.Mode().IsRegular()
}

// hookBinaryHasExecutableExtension reports whether path ends in a suffix
// Windows can launch.
func hookBinaryHasExecutableExtension(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	for _, want := range executableExtensions {
		if ext == want {
			return true
		}
	}
	return false
}

// privateByACL reports whether the object at path grants nothing beyond the
// current user.
//
// Windows cannot answer this from the mode: os.FileMode there carries only the
// read-only attribute, so 0666 always contains 0o022 and 0o077 and the POSIX
// checks would refuse every writable file. The DACL is the real answer, and it
// needs a handle, which is why these predicates take the path.
//
// The rule is deliberately looser than the notification ledger's "exactly one
// ACE": a settings file may sit in a project directory whose ACL the user
// configured, and refusing every such file would make the store unusable. What
// must hold is narrower and checkable: every allow ACE names the current user,
// and no other trustee is granted anything. Inherited ACEs are included in what
// GetSecurityInfo returns, so a parent's grant is judged here too rather than
// trusted or waved through.
func privateByACL(path string) bool {
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	// FILE_FLAG_BACKUP_SEMANTICS lets the call open a directory too, and
	// FILE_FLAG_OPEN_REPARSE_POINT keeps a link from being followed: the DACL
	// must describe the entry the caller named.
	// READ_CONTROL is required, not optional: GetSecurityInfo fails without it and
	// privateByACL would then answer false for every file, making plan report every
	// settings file invalid. FILE_READ_ATTRIBUTES alone is not enough — the same
	// pair is used by go-core/events/persist_file_windows.go for the same reason.
	handle, err := windows.CreateFile(pathPtr, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false
	}
	sd, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !owner.Equals(user.User.Sid) {
		return false
	}
	// SE_DACL_PROTECTED is NOT required here. Requiring it would refuse a file
	// whose DACL is inherited from an ordinary project directory — including the
	// settings file this build itself writes — and plan would call every such file
	// invalid. The question this predicate must answer is "who can read it", and
	// GetSecurityInfo returns the inherited ACEs too, so they are judged below
	// like any other grant.
	if _, _, err := sd.Control(); err != nil {
		return false
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return false
	}
	for index := uint32(0); index < uint32(dacl.AceCount); index++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, index, &ace); err != nil {
			return false
		}
		switch ace.Header.AceType {
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			// Judged below.
		case windows.ACCESS_DENIED_ACE_TYPE:
			// A deny ACE only narrows access, so it cannot widen the audience.
			continue
		default:
			// Any other allow-shaped ACE (object, callback, conditional) also grants
			// access to a trustee, and refusing to recognise it would silently treat a
			// real grant as absent. Unknown kinds are refused rather than skipped.
			return false
		}
		// SidStart is the start of the variable-length SID inside an allow ACE.
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.Equals(user.User.Sid) {
			return false
		}
	}
	return true
}

func fileModeIsPrivate(_ os.FileInfo, path string) bool {
	return privateByACL(path)
}

func dirModeIsPrivate(_ os.FileInfo, path string) bool {
	return privateByACL(path)
}
