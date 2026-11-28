package prompts

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
)

func cryptoRead(buffer []byte) (int, error) { return rand.Read(buffer) }

// createExclusive publishes backup bytes without overwriting any entry.
func createExclusive(target string, payload []byte) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Write(payload); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	return file.Close()
}

// replaceValidated swaps the target only after the staged bytes read back intact.
func replaceValidated(target string, payload []byte) error {
	file, err := os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+".agentisland-*.tmp")
	if err != nil {
		return err
	}
	staged := file.Name()
	defer os.Remove(staged)
	if _, err := file.Write(payload); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	readBack, err := os.ReadFile(staged)
	if err != nil || string(readBack) != string(payload) {
		return errors.New("staged instruction bytes differ")
	}
	return os.Rename(staged, target)
}
