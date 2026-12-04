package skillspackage

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"sort"
	"strings"

	"agentisland.local/core/prompts"
)

const (
	MaxNodes = 512
	MaxFiles = 256
	MaxBytes = 32 * 1024 * 1024
	MaxFile  = 4 * 1024 * 1024
)

// scanLimit carries the per-mode caps: recovery records keep one extra file
// and a small receipt, so the record scan allows a little more than a skill.
type scanLimit struct {
	nodes int
	files int
	bytes int
}

var (
	skillLimit  = scanLimit{nodes: MaxNodes, files: MaxFiles, bytes: MaxBytes}
	recordLimit = scanLimit{nodes: MaxNodes + 2, files: MaxFiles + 1, bytes: MaxBytes + 4096}
)

type node struct {
	bytes      []byte
	executable bool
	present    bool
}

type Tree struct {
	Nodes    map[string]node
	Bytes    int
	Files    int
	Revision string
	rootInfo os.FileInfo
}

// Scan reads a skill tree with the same bounds and revision hash the Rust
// build uses. Links and special files are refused rather than followed.
func Scan(root string) (Tree, error) {
	directory, err := openDirectory(root)
	if err != nil {
		return Tree{}, refusal(err, "目录不可读或为链接，未修改文件")
	}
	defer directory.Close()
	return scanDirectory(directory)
}

func scanDirectory(directory *os.File) (Tree, error) {
	return scanBounded(directory, skillLimit)
}

func scanBounded(directory *os.File, limit scanLimit) (Tree, error) {
	tree := Tree{Nodes: map[string]node{}}
	if err := walk(directory, "", 0, &tree, limit); err != nil {
		return Tree{}, err
	}
	tree.Revision = revision(tree.Nodes)
	return tree, nil
}

func revision(nodes map[string]node) string {
	hash := sha256.New()
	names := make([]string, 0, len(nodes))
	for name := range nodes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		item := nodes[name]
		var length [8]byte
		binary.LittleEndian.PutUint64(length[:], uint64(len(name)))
		hash.Write(length[:])
		hash.Write([]byte(name))
		present, executable := byte(0), byte(0)
		if item.present {
			present = 1
		}
		if item.executable {
			executable = 1
		}
		hash.Write([]byte{present, executable})
		if item.present {
			binary.LittleEndian.PutUint64(length[:], uint64(len(item.bytes)))
			hash.Write(length[:])
			hash.Write(item.bytes)
		}
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func walk(dir *os.File, prefix string, depth int, tree *Tree, limit scanLimit) error {
	if depth > 12 {
		return errors.New("技能目录深度超过支持上限，未截断读取")
	}
	names, err := listNames(dir, limit.nodes)
	if err != nil {
		return err
	}
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		folded := strings.ToLower(name)
		if seen[folded] {
			return errors.New("技能文件名有大小写冲突")
		}
		seen[folded] = true
		if strings.HasPrefix(name, ".") || credentialName(name) {
			return errors.New("技能包含隐藏或凭据文件，拒绝复制")
		}
		if len(tree.Nodes) >= limit.nodes {
			return errors.New("技能超过 512 项，未截断安装")
		}
		relative := name
		if prefix != "" {
			relative = prefix + "/" + name
		}
		if err := readNode(dir, name, relative, depth, tree, limit); err != nil {
			return err
		}
	}
	return nil
}

func readNode(dir *os.File, name, relative string, depth int, tree *Tree, limit scanLimit) error {
	file, err := openChild(dir, name, false)
	if err != nil {
		return errors.New("技能文件不可读、已变化或为链接")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return errors.New("技能文件信息不可读")
	}
	if info.IsDir() {
		tree.Nodes[relative] = node{}
		if err := walk(file, relative, depth+1, tree, limit); err != nil {
			return err
		}
	} else {
		if !info.Mode().IsRegular() {
			return errors.New("技能包含特殊文件，拒绝复制")
		}
		if info.Size() > MaxFile || tree.Files >= limit.files {
			return errors.New("技能文件数量或大小超过上限")
		}
		data, err := readRegular(file, info, MaxFile)
		if err != nil {
			return err
		}
		if prompts.KnownPrivate(strings.ToValidUTF8(string(data), "�")) {
			return errors.New("技能文件含已识别的凭据形式，拒绝复制；未输出内容")
		}
		tree.Bytes += len(data)
		if tree.Bytes > limit.bytes {
			return errors.New("技能包超过 32 MiB，未截断安装")
		}
		tree.Files++
		tree.Nodes[relative] = node{bytes: data, executable: info.Mode().Perm()&0o100 != 0, present: true}
	}
	if !stillChild(dir, name, info) {
		return errors.New("技能文件在扫描中变化，请重新选择")
	}
	return nil
}

func credentialName(name string) bool {
	switch name {
	case "auth.json", "credentials.json", "credentials", "id_rsa", "id_ed25519":
		return true
	}
	return false
}

func replaceSkill(tree *Tree, content []byte) error {
	if len(content) > MaxFile || prompts.KnownPrivate(strings.ToValidUTF8(string(content), "�")) {
		return errors.New("技能正文超过4 MiB或包含已识别的凭据，未修改文件")
	}
	node, ok := tree.Nodes["SKILL.md"]
	if !ok || !node.present {
		return errors.New("技能正文缺失")
	}
	size := tree.Bytes - len(node.bytes) + len(content)
	if size > MaxBytes {
		return errors.New("修改后技能包超过32 MiB，未修改文件")
	}
	node.bytes = content
	tree.Nodes["SKILL.md"] = node
	tree.Bytes = size
	tree.Revision = revision(tree.Nodes)
	return nil
}
