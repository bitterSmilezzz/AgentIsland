package skillspackage

import (
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"agentisland.local/core/prompts"
)

func validComponent(name string) bool {
	return name != "" && name != "." && name != ".." && len(name) <= 255 && utf8.ValidString(name) &&
		!strings.ContainsAny(name, "/\\") && !strings.ContainsFunc(name, unicode.IsControl) && !prompts.KnownPrivate(name)
}

func listNames(dir *os.File, limit int) ([]string, error) {
	// Open a fresh directory description so repeated scans do not share offsets.
	stream, err := openChild(dir, ".", true)
	if err != nil {
		return nil, errors.New("目录扫描不可用")
	}
	defer stream.Close()
	var names []string
	for {
		batch, err := stream.Readdirnames(64)
		for _, name := range batch {
			if name == ".DS_Store" {
				continue
			}
			if !validComponent(name) {
				return nil, errors.New("技能包包含不受支持的文件名")
			}
			names = append(names, name)
			if len(names) > limit {
				return nil, errors.New("技能目录条目超过上限，未截断安装")
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, errors.New("技能目录读取不完整")
		}
	}
	slices.Sort(names)
	return names, nil
}

func sameMetadata(before, after os.FileInfo) bool {
	return os.SameFile(before, after) && before.Mode() == after.Mode() && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

func stillChild(parent *os.File, name string, expected os.FileInfo) bool {
	file, err := openChild(parent, name, expected.IsDir())
	if err != nil {
		return false
	}
	defer file.Close()
	current, err := file.Stat()
	return err == nil && sameMetadata(expected, current)
}

func readRegular(file *os.File, before os.FileInfo, limit int) ([]byte, error) {
	if !before.Mode().IsRegular() || before.Size() > int64(limit) {
		return nil, errors.New("文件类型或大小不受支持")
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	after, err := file.Stat()
	if err != nil || len(data) > limit || int64(len(data)) != before.Size() || !sameMetadata(before, after) {
		return nil, errors.New("技能文件在扫描中变化，请重新选择")
	}
	return data, nil
}
