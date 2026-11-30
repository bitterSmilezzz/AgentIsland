package config

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// MaxBackupGenerations bounds the new backups for one configuration file.
const MaxBackupGenerations = 20

// createBackup copies the previous config under a stable basename. The
// sequence orders retention. The random suffix keeps old audit references
// distinct even if an operator removes all earlier backups.
func createBackup(path string, data []byte) (string, []string, error) {
	dir := filepath.Dir(path)
	scope := sha256.Sum256([]byte(filepath.Base(path)))
	prefix := fmt.Sprintf("config.backup.v2-%x-", scope[:16])
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", nil, err
	}
	var names []string
	var latest uint64
	for _, entry := range entries {
		suffix, ok := strings.CutPrefix(entry.Name(), prefix)
		if !ok || !entry.Type().IsRegular() {
			continue
		}
		sequence, nonce, ok := strings.Cut(suffix, "-")
		if !ok || len(sequence) != 20 || len(nonce) != 32 {
			continue
		}
		n, err := strconv.ParseUint(sequence, 10, 64)
		if err != nil || fmt.Sprintf("%020d", n) != sequence {
			continue
		}
		if _, err := hex.DecodeString(nonce); err != nil {
			continue
		}
		latest = max(latest, n)
		names = append(names, entry.Name())
	}
	if latest == ^uint64(0) {
		return "", nil, errors.New("config: backup sequence exhausted")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", nil, err
	}
	name := fmt.Sprintf("%s%020d-%x", prefix, latest+1, nonce)
	fullPath := filepath.Join(dir, name)
	if err := writeBackup(fullPath, data); err != nil {
		return "", nil, err
	}
	if excess := len(names) + 1 - MaxBackupGenerations; excess > 0 {
		slices.Sort(names)
		return name, names[:excess], nil
	}
	return name, nil, nil
}
