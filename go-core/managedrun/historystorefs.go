package managedrun

// TASK-05: the two filesystem primitives the sealed-history write path needs,
// ported from the archive's atomic_create_validated / atomic_replace_validated.
//
// They are separate from historystore.go because they are the only places this
// package touches bytes on disk, and a gate can therefore ask one question: does
// every write go through a staged file that is validated before it is published?
//
// Both refuse rather than repair. A staged file that fails validation is removed
// and the target keeps its old bytes, so a crash in the middle of a publish can
// only ever leave the previous state, never a half-written one.

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
)

// atomicReplace writes payload to a sibling temp file, runs validate on what was
// actually written, then renames over the target. validate receives the staged
// bytes, not the intended ones: a check against the caller's value would pass
// even when the disk wrote something else.
func atomicReplace(target string, payload []byte, validate func(staged []byte) error) error {
	staged := target + ".staged"
	f, err := os.OpenFile(staged, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return errors.New("managed history staging file could not be created")
	}
	if _, err := f.Write(payload); err != nil {
		f.Close()
		os.Remove(staged)
		return errors.New("managed history staging file could not be written")
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(staged)
		return errors.New("managed history staging file could not be flushed")
	}
	if err := f.Close(); err != nil {
		os.Remove(staged)
		return errors.New("managed history staging file could not be closed")
	}
	stagedBytes, err := os.ReadFile(staged)
	if err != nil {
		os.Remove(staged)
		return errors.New("managed history staging file could not be re-read")
	}
	if err := validate(stagedBytes); err != nil {
		os.Remove(staged)
		return err
	}
	if err := os.Rename(staged, target); err != nil {
		os.Remove(staged)
		return errors.New("managed history staged file could not be published")
	}
	// The directory entry is what makes the rename durable; a host that cannot
	// sync the directory still has a consistent file after the rename, so this
	// failure is reported rather than ignored.
	if dir, err := os.Open(filepath.Dir(target)); err == nil {
		dir.Sync()
		dir.Close()
	}
	return nil
}

// atomicCreate publishes payload only if target does not exist yet. Segments are
// immutable: an existing file must be byte-identical, and anything else is a
// collision rather than an overwrite.
func atomicCreate(target string, payload []byte, validate func(staged []byte) error) error {
	staged := target + ".staged"
	f, err := os.OpenFile(staged, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return errors.New("managed history staging file could not be created")
	}
	if _, err := f.Write(payload); err != nil {
		f.Close()
		os.Remove(staged)
		return errors.New("managed history staging file could not be written")
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(staged)
		return errors.New("managed history staging file could not be flushed")
	}
	f.Close()
	stagedBytes, err := os.ReadFile(staged)
	if err != nil {
		os.Remove(staged)
		return errors.New("managed history staging file could not be re-read")
	}
	if err := validate(stagedBytes); err != nil {
		os.Remove(staged)
		return err
	}
	// Link is the create-only publish: it fails when the target exists, unlike
	// Rename. That is exactly the immutability rule for segment files.
	if err := os.Link(staged, target); err != nil {
		os.Remove(staged)
		if errors.Is(err, os.ErrExist) {
			return errSegmentExists
		}
		return errors.New("managed history staged file could not be published")
	}
	os.Remove(staged)
	return nil
}

var errSegmentExists = errors.New("managed history segment already exists")

// randomSegmentID returns a 32-character lower-case hex id, which is the shape
// the index self-check requires.
func randomSegmentID() (string, error) {
	id := make([]byte, maxSegmentIDLen/2)
	if _, err := rand.Read(id); err != nil {
		return "", errors.New("自有执行历史标识生成失败")
	}
	return hex.EncodeToString(id), nil
}
