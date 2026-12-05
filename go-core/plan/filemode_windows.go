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
	return privateACLHandle(handle)
}

func privateACLHandle(handle windows.Handle) bool {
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
		switch aceTypeClass(ace.Header.AceType) {
		case aceAllowsAccess:
			// Only the basic allow reaches here: its SID sits at SidStart, the one
			// shape this code can read. Judged below.
		case aceDeniesOrAudits:
			// Deny and audit/alarm entries never grant access, so none may be read
			// as a grant or used to call the object non-private.
			continue
		default:
			// Every other allow form (object, callback, compound) decides access
			// through GUIDs or conditional expressions this code does not evaluate.
			// Refusing is the safe answer; skipping would hide a real grant.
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

// ACE type classes, so the classification is one named decision instead of a
// switch that has to be re-derived at each call site.
const (
	aceAllowsAccess = iota
	aceDeniesOrAudits
	aceUnreadableGrant
)

// ACE_HEADER AceType values, from the Windows access-control model. x/sys/windows
// exports only the first two, so the rest are named here; the mapping is the one
// the platform documents:
//
//	0  ACCESS_ALLOWED_ACE_TYPE                 allow, SID at a fixed offset
//	1  ACCESS_DENIED_ACE_TYPE                  deny
//	2  SYSTEM_AUDIT_ACE_TYPE                   audit
//	3  SYSTEM_ALARM_ACE_TYPE                   alarm
//	4  ACCESS_ALLOWED_COMPOUND_ACE_TYPE        allow, reserved shape
//	5  ACCESS_ALLOWED_OBJECT_ACE_TYPE          allow, GUID-scoped
//	6  ACCESS_DENIED_OBJECT_ACE_TYPE           deny, GUID-scoped
//	7  SYSTEM_AUDIT_OBJECT_ACE_TYPE            audit, GUID-scoped
//	8  SYSTEM_ALARM_OBJECT_ACE_TYPE            alarm, GUID-scoped
//	9  ACCESS_ALLOWED_CALLBACK_ACE_TYPE        allow, conditional
//	10 ACCESS_DENIED_CALLBACK_ACE_TYPE         deny, conditional
//	11 ACCESS_ALLOWED_CALLBACK_OBJECT_ACE_TYPE allow, GUID + condition
//	12 ACCESS_DENIED_CALLBACK_OBJECT_ACE_TYPE  deny, GUID + condition
//	13..16                                     audit/alarm callback forms
//	17..19                                     SYSTEM_MANDATORY_LABEL / RESOURCE_ATTRIBUTE / SCOPED_POLICY
//
// Only 0 can be read by this code; 1-3 and 6-12 in their deny/audit half never
// grant access; everything else is an allow form whose audience cannot be
// determined without evaluating GUIDs or conditions.
func aceTypeClass(aceType uint8) int {
	switch aceType {
	case windows.ACCESS_ALLOWED_ACE_TYPE:
		return aceAllowsAccess
	case windows.ACCESS_DENIED_ACE_TYPE,
		2, 3, // SYSTEM_AUDIT / SYSTEM_ALARM
		6, 7, 8, // DENIED_OBJECT, AUDIT_OBJECT, ALARM_OBJECT
		10, 12, // DENIED_CALLBACK, DENIED_CALLBACK_OBJECT
		13, 14, 15, 16, // audit/alarm callback forms
		17, 18, 19: // MANDATORY_LABEL / RESOURCE_ATTRIBUTE / SCOPED_POLICY_ID
		// None of these grant a trustee read access. The SYSTEM_* forms state a
		// policy (integrity level, resource property, scoped policy) rather than an
		// audience, so skipping them is right: refusing would reject an ordinary
		// file that merely carries a mandatory label.
		return aceDeniesOrAudits
	default:
		// 4, 5, 9, 11 are allow forms this code cannot read.
		return aceUnreadableGrant
	}
}
func fileModeIsPrivate(_ os.FileInfo, path string) bool {
	return privateByACL(path)
}

func dirModeIsPrivate(_ os.FileInfo, path string) bool {
	return privateByACL(path)
}
