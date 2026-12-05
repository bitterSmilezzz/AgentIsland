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
		// ACE type values, per the Win32 ACE_HEADER AceType enumeration: the deny
		// family is {1 basic, 6 object, 8 callback, 10 callback-object}; the allow
		// family is {0 basic, 4 object-compound, 5 object, 9 callback}. Only the basic
		// allow is parsed here — its SID sits at a fixed offset. The object and
		// callback forms carry GUIDs and conditional expressions that decide who
		// really gets access, so they are refused rather than guessed at: treating
		// them as absent would silently drop a real grant.
		const (
			accessDeniedBasic          = 1
			accessDeniedObject         = 6
			accessDeniedCallback       = 8
			accessDeniedCallbackObject = 10
		)
		switch ace.Header.AceType {
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			// Judged below: the SID is at SidStart.
		case accessDeniedBasic, accessDeniedObject, accessDeniedCallback, accessDeniedCallbackObject:
			// Every deny kind narrows access; none grants anything, so none may be
			// read as a grant or used to call the object non-private.
			continue
		default:
			// Any other allow-shaped ACE (object-compound, object, callback) grants
			// access to a trustee through GUIDs or conditions this code does not
			// evaluate. Refusing is the safe answer; skipping would hide a grant.
			return false
		}
		// SidStart is the start of the variable-length SID inside an allow ACE.
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.Equals(user.User.Sid) && !systemTrustee(sid) {
			return false
		}
	}
	return true
}

// systemTrustee reports whether the SID is one of the machine's own authorities.
//
// THIS IS AN OPEN PRODUCT DECISION, not a settled contract. Neither docs/需求.md nor
// the ADRs define what "private" means once the answer comes from a DACL, and
// accepting SYSTEM and Administrators is a choice this build makes rather than a
// rule it was given: a settings file in %TEMP% or under a user profile normally
// inherits those entries, and refusing them would make every such file invalid.
// The alternative reading — only the current user, nothing else — would be
// stricter than POSIX 0o022/0o077, which refuse group and other but not the
// operator's own machine. Recorded as a pending decision in GW-11; whoever settles
// it must also settle this function and the Windows cases beside it.
//
// The SIDs are the well-known LOCAL_SYSTEM (S-1-5-18) and BUILTIN\Administrators
// (S-1-5-32-544), matched literally so the check does not depend on account names.
func systemTrustee(sid *windows.SID) bool {
	if sid == nil {
		return false
	}
	text := sid.String()
	// S-1-5-18 SYSTEM; S-1-5-32-544 BUILTIN\Administrators.
	return text == "S-1-5-18" || text == "S-1-5-32-544"
}
func fileModeIsPrivate(_ os.FileInfo, path string) bool {
	return privateByACL(path)
}

func dirModeIsPrivate(_ os.FileInfo, path string) bool {
	return privateByACL(path)
}
