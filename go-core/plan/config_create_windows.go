package plan

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

func privateSecurityAttributes(inherit string) (*windows.SecurityAttributes, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sid := user.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;" + inherit + ";FA;;;" + sid + ")")
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}, nil
}

func createPrivateTemp(dir string) (*os.File, error) {
	attrs, err := privateSecurityAttributes("")
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, ".tmp-"+rand.Text())
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE|windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE, attrs, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(handle), path)
	if !privateACLHandle(handle) {
		file.Close()
		os.Remove(path)
		return nil, os.ErrPermission
	}
	return file, nil
}

// mkdirOwned is mkdirPrivate for callers outside this package; mkdirPrivate
// itself keeps its narrow use on the records path.
func mkdirOwned(path string) error { return mkdirPrivate(path) }

func mkdirPrivate(path string) error {
	attrs, err := privateSecurityAttributes("OICI")
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.CreateDirectory(name, attrs)
}

// ensurePrivateRecordsDir only assigns security attributes when creating the records leaf.
// Existing paths must already satisfy the same checks as the read path.
func ensurePrivateRecordsDir(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := mkdirPrivate(path); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !dirModeIsPrivate(info, path) {
		return os.ErrPermission
	}
	return nil
}
