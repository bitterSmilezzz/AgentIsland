//go:build windows

package plan

import (
	"os"

	"golang.org/x/sys/windows"
)

// Windows has no inode in the POSIX sense, but the handle API reports the pair
// that plays the same part: the volume serial number identifies the file system,
// the file index identifies the file within it. Together they answer the one
// question this identity exists for — whether the path still names the same file
// after a replacement.
//
// All fields come from ONE handle in ONE call, and nothing is cached. Reading them
// separately would let a file be replaced between two reads and mix one file's
// volume serial with another file's index — an identity that looks verified while
// describing neither file, which is exactly what this mechanism exists to catch.
// A cache would be worse still: a cached answer is an answer about the past.
func platformIdentity(info os.FileInfo, path string) (fileIdentity, bool) {
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return fileIdentity{}, false
	}
	// FILE_FLAG_BACKUP_SEMANTICS lets the call open a directory too, and
	// FILE_FLAG_OPEN_REPARSE_POINT keeps a link from being followed: the identity
	// must describe the entry the capture path actually names.
	// FILE_READ_ATTRIBUTES, not zero: GetFileInformationByHandle needs a handle with
	// metadata access, and a handle opened for no access is refused on some file
	// systems and protected paths — which would leave every field zero and make the
	// capture refuse, with nothing visible in a cross-compile.
	handle, err := windows.CreateFile(pathPtr, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return fileIdentity{}, false
	}
	defer windows.CloseHandle(handle)
	var data windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &data); err != nil {
		return fileIdentity{}, false
	}
	stamp := data.CreationTime.Nanoseconds()
	return fileIdentity{
		device:      uint64(data.VolumeSerialNumber),
		inode:       uint64(data.FileIndexHigh)<<32 | uint64(data.FileIndexLow),
		createdSec:  stamp / 1e9,
		createdNsec: uint32(stamp % 1e9),
	}, true
}

// SourceIdentityAvailable reports whether this build can read the device and
// inode a capture source identity needs.
func SourceIdentityAvailable() bool { return true }
