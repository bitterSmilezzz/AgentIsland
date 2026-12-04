//go:build windows

package plan

import (
	"os"
	"strconv"
	"sync"

	"golang.org/x/sys/windows"
)

// Windows has no inode in the POSIX sense, but the handle API reports the pair
// that plays the same part: the volume serial number identifies the file system,
// the file index identifies the file within it. Together they answer the one
// question this identity exists for — whether the path still names the same file
// after a replacement.
//
// The handle is opened on the full path. os.FileInfo.Name is only the base name,
// so opening on it fails and leaves every field zero, which resolveSource then
// refuses — an implementation that looked right and captured nothing.
func fileInformation(path string) (windows.ByHandleFileInformation, bool) {
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return windows.ByHandleFileInformation{}, false
	}
	// FILE_FLAG_BACKUP_SEMANTICS lets the call open a directory too, and
	// FILE_FLAG_OPEN_REPARSE_POINT keeps a link from being followed: the identity
	// must describe the entry the capture path actually names.
	handle, err := windows.CreateFile(pathPtr, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return windows.ByHandleFileInformation{}, false
	}
	defer windows.CloseHandle(handle)
	var data windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &data); err != nil {
		return windows.ByHandleFileInformation{}, false
	}
	return data, true
}

// identityCache keeps one handle's data per path so the three fields come from
// ONE call. Opening three would let a replacement between them mix one file's
// volume serial with another's file index — an identity that looks verified while
// it describes neither file, which is exactly what this mechanism exists to catch.
var identityCache sync.Map

// cacheKey includes the stat this build already read, so a replaced file cannot be
// served from an older entry: a replacement changes size or modification time in
// the same instant the path is re-checked.
func cacheKey(path string, info os.FileInfo) string {
	if info == nil {
		return path
	}
	return path + "|" + strconv.FormatInt(info.Size(), 10) + "|" + strconv.FormatInt(info.ModTime().UnixNano(), 10)
}

func cachedInformation(path string, info os.FileInfo) (windows.ByHandleFileInformation, bool) {
	key := cacheKey(path, info)
	if value, ok := identityCache.Load(key); ok {
		data, typed := value.(windows.ByHandleFileInformation)
		if typed {
			return data, true
		}
	}
	data, ok := fileInformation(path)
	if ok {
		identityCache.Store(key, data)
	}
	return data, ok
}

// deviceOf returns the volume serial number.
func deviceOf(info os.FileInfo, path string) uint64 {
	if data, ok := cachedInformation(path, info); ok {
		return uint64(data.VolumeSerialNumber)
	}
	return 0
}

// inodeOf returns the file index, which stays the same across renames within a
// volume and changes when the file is replaced.
func inodeOf(info os.FileInfo, path string) uint64 {
	if data, ok := cachedInformation(path, info); ok {
		return uint64(data.FileIndexHigh)<<32 | uint64(data.FileIndexLow)
	}
	return 0
}

// createdAt returns the creation timestamp, which an append does not move.
func createdAt(info os.FileInfo, path string) (int64, uint32) {
	if data, ok := cachedInformation(path, info); ok {
		stamp := data.CreationTime.Nanoseconds()
		return stamp / 1e9, uint32(stamp % 1e9)
	}
	return 0, 0
}

// SourceIdentityAvailable reports whether this build can read the device and
// inode a capture source identity needs.
func SourceIdentityAvailable() bool { return true }
