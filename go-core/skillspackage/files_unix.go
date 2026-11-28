//go:build darwin || linux

package skillspackage

import (
	"errors"
	"os"
	"sort"
	"strings"

	"golang.org/x/sys/unix"
)

const readFlags = unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK

func openDirectory(path string) (*os.File, error) {
	fd, err := unix.Open(path, readFlags|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

func openChild(parent *os.File, name string, directory bool) (*os.File, error) {
	flags := readFlags
	if directory {
		flags |= unix.O_DIRECTORY
	}
	fd, err := unix.Openat(int(parent.Fd()), name, flags, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func writeNew(parent *os.File, name string, data []byte, executable bool) error {
	if !validComponent(name) {
		return errors.New("技能包包含不受支持的文件名")
	}
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return errors.New("技能暂存文件创建失败，未覆盖原文件")
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return errors.New("技能暂存写入失败")
	}
	if err := file.Sync(); err != nil {
		return errors.New("技能暂存写入失败")
	}
	if executable {
		if err := unix.Fchmod(fd, 0o700); err != nil {
			return errors.New("技能执行位无法保留")
		}
	}
	return nil
}

func createDirExclusive(parent *os.File, name string) (*os.File, error) {
	if !validComponent(name) {
		return nil, errors.New("技能包包含不受支持的文件名")
	}
	if err := unix.Mkdirat(int(parent.Fd()), name, 0o700); err != nil {
		return nil, errors.New("目录无法独占创建，未覆盖现有文件")
	}
	return openChild(parent, name, true)
}

func ensureChildDir(parent *os.File, name string) error {
	if !validComponent(name) {
		return errors.New("技能包包含不受支持的文件名")
	}
	if err := unix.Mkdirat(int(parent.Fd()), name, 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
		return errors.New("目录无法创建，未修改已有文件")
	}
	return nil
}

// stageTree copies a scanned tree into a fresh record directory and then
// rescans it: a mismatch means the copy never becomes publishable.
func stageTree(dir *os.File, tree Tree) error {
	names := make([]string, 0, len(tree.Nodes))
	for name := range tree.Nodes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		item := tree.Nodes[name]
		parts := strings.Split(name, "/")
		current, err := openChild(dir, ".", true)
		if err != nil {
			return errors.New("暂存目录不可用")
		}
		for _, part := range parts[:len(parts)-1] {
			next, err := openChild(current, part, true)
			current.Close()
			if err != nil {
				return errors.New("技能文件不可读、已变化或为链接")
			}
			current = next
		}
		last := parts[len(parts)-1]
		if item.present {
			err = writeNew(current, last, item.bytes, item.executable)
		} else {
			var created *os.File
			created, err = createDirExclusive(current, last)
			if created != nil {
				created.Close()
			}
		}
		current.Close()
		if err != nil {
			return err
		}
	}
	scanned, err := scanDirectory(dir)
	if err != nil || scanned.Revision != tree.Revision {
		return errors.New("技能暂存校验失败，未发布")
	}
	return nil
}
