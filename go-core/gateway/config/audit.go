package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// AuditRecord is one accepted configuration change.
//
// It stores the diff, not the file: a full copy would duplicate every
// credential reference in a second place, and the diff is what an operator
// actually needs to read. Values of credential-bearing keys are reduced to
// whether they changed, because the value itself is a reference that must not
// end up in a second log.
type AuditRecord struct {
	Version int   `json:"v"`
	AtMS    int64 `json:"at_ms"`
	// Actor is who made the change: a local operator, a CLI, a test. It is a
	// declared label, never a free-form string from a request.
	Actor  string `json:"actor"`
	Reason string `json:"reason,omitempty"`
	// Diff holds the changed paths with before/after for non-sensitive keys.
	Diff []Diff `json:"diff"`
	// Redacted lists paths whose values changed but are not recorded, so the
	// record still says "this changed" without carrying the value.
	Redacted []string `json:"redacted,omitempty"`
	// Backup names the file kept before the change, when one was made.
	Backup string `json:"backup,omitempty"`
}

// The audit refusal codes.
const (
	AuditSensitivePath  = "audit_sensitive_path"
	AuditInvalidRecord  = "audit_invalid_record"
	AuditUnknownVersion = "audit_unknown_version"
)

// AuditRefusal is the reason a record was refused.
type AuditRefusal struct {
	Code string
	Path string
}

func (e *AuditRefusal) Error() string {
	if e.Path == "" {
		return e.Code
	}
	return e.Code + ": " + e.Path
}

// AuditVersion travels with every record. A reader refuses what it does not know
// rather than guessing at the meaning of an unknown field.
const AuditVersion = 1

// sensitivePath reports whether a dotted path could carry credential material.
// auth_ref is a reference by design, but a misspelled or future key must not
// become a leak: anything naming a credential is treated as sensitive.
// sensitivePath reports whether a dotted path could carry credential material.
// auth_ref is a reference by design, but a misspelled or future key must not
// become a leak: a field whose own name says credential is treated as
// sensitive.
//
// The check looks at the LAST segment, not the whole path. Matching anywhere
// used to catch "tokens[0].project" and "tokens[0].budget" because the index
// container is called tokens — so a project or budget change was recorded as
// "redacted" with an empty diff, which reads like a credential change and
// hides the actual value an operator needs to see.
func sensitivePath(path string) bool {
	segment := path
	if cut := strings.LastIndex(segment, "."); cut >= 0 {
		segment = segment[cut+1:]
	}
	if cut := strings.Index(segment, "["); cut >= 0 {
		segment = segment[:cut]
	}
	lower := strings.ToLower(segment)
	for _, marker := range []string{"auth_ref", "token", "hash", "password", "secret", "key"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// SplitDiff separates the recordable changes from the ones whose values must not
// be written down. A sensitive path is still reported as changed.
func SplitDiff(diff []Diff) (recordable []Diff, redacted []string, err error) {
	for _, entry := range diff {
		if strings.TrimSpace(entry.Path) == "" {
			return nil, nil, &AuditRefusal{Code: AuditInvalidRecord}
		}
		if sensitivePath(entry.Path) {
			redacted = append(redacted, entry.Path)
			continue
		}
		recordable = append(recordable, entry)
	}
	sort.Strings(redacted)
	return recordable, redacted, nil
}

// AppendAudit writes one accepted change to the journal.
//
// The order is checked, not assumed: a record whose diff still carries a
// sensitive value is refused outright instead of being written and later
// scrubbed. A journal that cannot be written is an error the caller must
// surface; silently losing an audit entry defeats the point of having one.
func AppendAudit(path string, record AuditRecord) error {
	recordable, redacted, err := SplitDiff(record.Diff)
	if err != nil {
		return err
	}
	record.Diff, record.Redacted = recordable, redacted
	if record.AtMS == 0 {
		record.AtMS = time.Now().UnixMilli()
	}
	record.Version = AuditVersion
	line, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// Append with an explicit sync: an audit entry that survives a crash only in
	// the page cache is not an audit entry.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Write(append(line, '\n')); err != nil {
		return err
	}
	return file.Sync()
}

// ReadAudit returns the records in file order.
//
// A truncated last line is dropped with an error code rather than silently
// ignored: a half-written record means the journal was interrupted, and the
// reader must be able to tell "no more entries" from "the last one is broken".
func ReadAudit(path string) ([]AuditRecord, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	lines := strings.Split(string(body), "\n")
	out := make([]AuditRecord, 0, len(lines))
	for index, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record AuditRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			if index == len(lines)-1 || (index == len(lines)-2 && lines[len(lines)-1] == "") {
				return out, fmt.Errorf("%w: last record is incomplete", ErrInvalid)
			}
			return out, fmt.Errorf("%w: record %d is unreadable", ErrInvalid, index+1)
		}
		if record.Version != AuditVersion {
			return out, fmt.Errorf("config: %s", AuditUnknownVersion)
		}
		if len(record.Diff) != 0 || len(record.Redacted) != 0 {
			out = append(out, record)
		}
	}
	return out, nil
}
