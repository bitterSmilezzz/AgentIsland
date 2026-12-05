package plan

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

type sourceIdentity struct {
	pathHash  string
	namespace []fileIdentity
	file      fileIdentity
}

type fileIdentity struct {
	device      uint64
	inode       uint64
	createdSec  int64
	createdNsec uint32
}

// equal reports whether two identities pin the same file and namespace.
func (s sourceIdentity) equal(other sourceIdentity) bool {
	if s.pathHash != other.pathHash || s.file != other.file || len(s.namespace) != len(other.namespace) {
		return false
	}
	for index := range s.namespace {
		if s.namespace[index] != other.namespace[index] {
			return false
		}
	}
	return true
}

func sourceRef(identity sourceIdentity) string {
	hash := sha256.New()
	hash.Write([]byte("claude-hook-source-v1"))
	hash.Write([]byte(identity.pathHash))
	hash.Write(uint64ToBytes(uint64(len(identity.namespace))))
	chain := append(append([]fileIdentity{}, identity.namespace...), identity.file)
	for _, file := range chain {
		hash.Write(uint64ToBytes(file.device))
		hash.Write(uint64ToBytes(file.inode))
		sign, age := uint64(0), uint64(file.createdSec)
		if file.createdSec < 0 {
			sign = 1
		}
		hash.Write([]byte{byte(sign)})
		hash.Write(uint64ToBytes(age))
		hash.Write(uint64ToBytes(uint64(file.createdNsec)))
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func uint64ToBytes(value uint64) []byte {
	result := make([]byte, 8)
	for index := 7; index >= 0; index-- {
		result[index] = byte(value)
		value >>= 8
	}
	return result
}

func absolutePlain(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	for index, part := range strings.Split(path, string(filepath.Separator)) {
		if index == 0 && part == "" {
			continue
		}
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func resolveSource(path string, roots []string, session string) (sourceIdentity, error) {
	// The platform capability is asked here, once, where the identity is used:
	// a build that cannot supply device/inode cannot verify a source at all, so
	// it refuses rather than comparing two zeros as the same file. Keeping this
	// out of fileIdentity.verifiable leaves that judgement a pure function of the
	// values.
	if !SourceIdentityAvailable() {
		return sourceIdentity{}, ErrorSource
	}
	if !absolutePlain(path) {
		return sourceIdentity{}, ErrorSource
	}
	if filepath.Ext(path) != ".jsonl" {
		return sourceIdentity{}, ErrorSource
	}
	if strings.TrimSuffix(filepath.Base(path), ".jsonl") != session {
		return sourceIdentity{}, ErrorSource
	}
	root := ""
	for _, candidate := range roots {
		relative, err := filepath.Rel(candidate, path)
		if err != nil {
			continue
		}
		if relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			continue
		}
		depth := 0
		for _, part := range strings.Split(relative, string(filepath.Separator)) {
			if part != "" && part != "." {
				depth++
			}
		}
		if depth > 0 && depth <= 5 {
			root = candidate
			break
		}
	}
	if root == "" {
		return sourceIdentity{}, ErrorSource
	}
	fileID, err := identityOf(path)
	if err != nil {
		return sourceIdentity{}, ErrorSource
	}
	namespace, err := namespaceOf(root, path)
	if err != nil {
		return sourceIdentity{}, ErrorSource
	}
	resolved := sourceIdentity{pathHash: digest([]byte(path)), namespace: namespace, file: fileID}
	if !resolved.verifiable() {
		return sourceIdentity{}, ErrorSource
	}
	return resolved, nil
}

func identityOf(path string) (fileIdentity, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return fileIdentity{}, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fileIdentity{}, ErrorSource
	}
	if !fileModeIsPrivate(info, path) {
		return fileIdentity{}, ErrorSource
	}
	return identityOfInfo(info, path), nil
}

func namespaceOf(root, path string) ([]fileIdentity, error) {
	relative, err := filepath.Rel(root, path)
	if err != nil {
		return nil, err
	}
	current := root
	var namespace []fileIdentity
	for _, part := range strings.Split(relative, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		if current == path {
			break
		}
		info, err := os.Lstat(current)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return nil, ErrorSource
		}
		if !dirModeIsPrivate(info, current) {
			return nil, ErrorSource
		}
		namespace = append(namespace, identityOfInfo(info, current))
	}
	return namespace, nil
}

// identityOfInfo takes the path as well as the FileInfo. Windows has no device
// and inode on FileInfo: they come from a handle opened on the exact path, and
// os.FileInfo.Name is only the base name — opening on it would fail and leave the
// identity all zeros, which resolveSource then refuses.
func identityOfInfo(info os.FileInfo, path string) fileIdentity {
	// One platform call for all fields: on Windows they come from a single handle,
	// and asking three times could straddle a replacement and mix two files.
	if identity, ok := platformIdentity(info, path); ok {
		return identity
	}
	return fileIdentity{}
}

// verifiable reports whether this identity can actually distinguish two files.
// A platform that cannot supply device and inode would otherwise compare two
// zeros as equal, so a same-path replacement would look like the same file —
// that is the opposite of what this identity exists for. An unverifiable
// identity is refused rather than trusted.
func (f fileIdentity) verifiable() bool {
	// A pure judgement of the values themselves. The platform's capability is not
	// folded in here: that would make this answer depend on the host, and a source
	// whose identities are all non-zero would be refused on a build that merely
	// has not implemented the fields yet. The capability is asked once, in
	// resolveSource, where the identity is actually used.
	return f.device != 0 && f.inode != 0
}

func (s sourceIdentity) verifiable() bool {
	if !s.file.verifiable() {
		return false
	}
	for _, directory := range s.namespace {
		if !directory.verifiable() {
			return false
		}
	}
	return true
}
