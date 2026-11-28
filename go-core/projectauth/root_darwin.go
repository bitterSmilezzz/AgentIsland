package projectauth

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// CaptureRoot pins a project directory without following a symbolic link at
// the final path component and verifies the same identity after resolution.
func CaptureRoot(path string) (RootIdentity, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !utf8.ValidString(path) || strings.ContainsRune(path, 0) {
		return RootIdentity{}, ErrRootInvalid
	}
	inputInfo, err := os.Lstat(path)
	if err != nil {
		return RootIdentity{}, rootIO(err)
	}
	if inputInfo.Mode()&os.ModeSymlink != 0 {
		return RootIdentity{}, ErrRootSymlink
	}
	if !inputInfo.IsDir() {
		return RootIdentity{}, ErrRootNotDirectory
	}
	inputFD, input, err := openDirectory(path)
	if err != nil {
		return RootIdentity{}, err
	}
	defer unix.Close(inputFD)
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return RootIdentity{}, rootIO(err)
	}
	canonicalFD, canonicalIdentity, err := openDirectory(canonical)
	if err != nil {
		return RootIdentity{}, err
	}
	defer unix.Close(canonicalFD)
	if input.VolumeID != canonicalIdentity.VolumeID || input.FileID != canonicalIdentity.FileID {
		return RootIdentity{}, ErrRootChanged
	}
	canonicalAfter, err := filepath.EvalSymlinks(path)
	if err != nil || canonicalAfter != canonical {
		return RootIdentity{}, ErrRootChanged
	}
	afterFD, after, err := openDirectory(path)
	if err != nil {
		return RootIdentity{}, ErrRootChanged
	}
	defer unix.Close(afterFD)
	if after.VolumeID != canonicalIdentity.VolumeID || after.FileID != canonicalIdentity.FileID {
		return RootIdentity{}, ErrRootChanged
	}
	canonicalIdentity.CanonicalPath = canonical
	return canonicalIdentity, nil
}

func openDirectory(path string) (int, RootIdentity, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, RootIdentity{}, rootIO(err)
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		unix.Close(fd)
		return -1, RootIdentity{}, ErrRootUnavailable
	}
	var fileID [16]byte
	binary.BigEndian.PutUint64(fileID[:8], stat.Ino)
	return fd, RootIdentity{Platform: "macos", VolumeID: uint64(stat.Dev), FileID: fileID}, nil
}

func rootIO(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return ErrRootMissing
	}
	if errors.Is(err, unix.ELOOP) {
		return ErrRootSymlink
	}
	if errors.Is(err, unix.ENOTDIR) {
		return ErrRootNotDirectory
	}
	return ErrRootUnavailable
}
