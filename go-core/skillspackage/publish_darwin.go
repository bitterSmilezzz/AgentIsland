package skillspackage

import (
	"errors"
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

func publishDirectory(from *os.File, source string, to *os.File, target string, swap bool) error {
	if !validComponent(source) || !validComponent(target) {
		return errors.New("技能包包含不受支持的文件名")
	}
	flags := uint32(unix.RENAME_EXCL)
	if swap {
		flags = unix.RENAME_SWAP
	}
	err := unix.RenameatxNp(int(from.Fd()), source, int(to.Fd()), target, flags)
	runtime.KeepAlive(from)
	runtime.KeepAlive(to)
	if err != nil {
		return errors.New("技能目录发布失败或目标已变化；暂存与旧目录保留")
	}
	return nil
}
