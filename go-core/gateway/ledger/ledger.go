// Package ledger is the gateway request journal. Records are append-only,
// fsynced at the required point, and bounded on disk. Two records describe
// one upstream attempt or cache response: intent and result. An intent
// without a result is incomplete.
package ledger

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	// SchemaVersion travels with every record. Readers reject unknown versions.
	SchemaVersion = 1
	// MaxRecordBytes bounds one line before it reaches the file.
	MaxRecordBytes = 2 * 1024
	// MaxBytes and MaxAge bound the whole journal.
	MaxBytes = 64 * 1024 * 1024
	MaxAge   = 7 * 24 * time.Hour
)

var ErrUnknownVersion = errors.New("ledger: unknown record schema")

// Status is a terminal request outcome. Incomplete is derived, not stored.
type Status string

const (
	StatusOK          Status = "ok"
	StatusFailed      Status = "failed"
	StatusInterrupted Status = "interrupted"
	StatusRejected    Status = "rejected"
)

// Intent is written and fsynced before any response header is sent.
type Intent struct {
	// RequestID links records from one gateway HTTP request. Attempt is its
	// one-based upstream attempt number, or zero for a cache response.
	// Older records have no RequestID and cannot be linked.
	RequestID string `json:"request_id,omitempty"`
	Attempt   int    `json:"attempt,omitempty"`
	Version   int    `json:"v"`
	ID        string `json:"id"`
	AtMS      int64  `json:"at_ms"`
	Token     string `json:"token"`
	Model     string `json:"model"`
	Upstream  string `json:"upstream"`
	// Strategy is the route's selection strategy. It is written for forensics
	// only: no reader folds entries by it, so Entry does not carry it. A field
	// that gains a reader must be added to Entry and to Reconcile together, or
	// the value is written and silently lost — see intent_fields_test.go.
	Strategy string         `json:"strategy,omitempty"`
	Redacted map[string]int `json:"redacted,omitempty"`
	// Requested is the model name the client asked for when an alias or a rule
	// resolved it to a different one. It is omitted when nothing was rewritten,
	// so an unchanged request keeps the record it always had.
	Requested string `json:"requested,omitempty"`
	// Routing is how the model was chosen: "direct", "alias:<name>" or
	// "rule:<name>". Empty on records written before routing was recorded.
	Routing string `json:"routing,omitempty"`
	// Tags are everything the governance plane recorded about this request. The
	// list carries three shapes, and a reader has to tell them apart:
	//
	//   - a bare value is a label a matching stage attached;
	//   - "tagged_by:<stage>" names the rule that attached that label, because a
	//     value alone cannot tell an operator which configuration line to edit;
	//   - "rewrite_applied:<stage>" and "rewrite_skipped:<stage>" are body edits
	//     that happened or were declared and did not.
	//
	// They share one list because they describe one request, but they mean three
	// different things — the prefix is what keeps a label from reading as an edit.
	//
	// Omitted when empty, so a record written before tags existed and one with
	// none attached are byte-identical. No schema bump: the field is optional and
	// readers that do not know it ignore it.
	Tags []string `json:"tags,omitempty"`
	// Project is the operator-declared billing project, frozen when the
	// request ran. Empty means the config declared none; it is not a project
	// named "".
	Project string `json:"project,omitempty"`
	// Account is the upstream billing account declared for the member that
	// answered. Empty means none was declared; it is not an account named "".
	Account string `json:"account,omitempty"`
	// GroupID identifies the token quota group at admission time.
	GroupID string `json:"group_id,omitempty"`
}

// Result is written after the stream ends (or fails before the header).
type Result struct {
	Version    int              `json:"v"`
	ID         string           `json:"id"`
	Status     Status           `json:"status"`
	DurationMS int64            `json:"duration_ms"`
	Usage      map[string]int64 `json:"usage,omitempty"`
	ErrorClass string           `json:"error_class,omitempty"`
}

// Entry is a reconciled view of one attempt or cache response.
type Entry struct {
	RequestID string
	Attempt   int
	ID        string
	Status    Status // StatusInterrupted means intent without result
	AtMS      int64
	Model     string
	Upstream  string
	Token     string
	// Requested and Routing carry the routing trail: what the client asked for
	// and how it was resolved. Both are empty on records written before the
	// gateway recorded them.
	Requested string
	Routing   string
	// Account is the upstream billing account frozen from the intent.
	Account string
	// GroupID is the quota group identity recorded on the intent.
	GroupID string
	// Tags carry the same three shapes as the intent: a bare label, the
	// "tagged_by:" rule name, and the two "rewrite_" outcomes. Empty means no
	// stage declared anything at all — not that a stage ran and did nothing,
	// which would have left a skipped tag.
	Tags []string
	// Project is the frozen billing project from the intent.
	Project    string
	Usage      map[string]int64
	ErrorClass string
	// DurationMS is the recorded elapsed time. It is 0 for an entry that never
	// produced a result, which callers must treat as "unknown", not as "fast".
	DurationMS int64
}

// Ledger owns one directory of ledger-<seq>.jsonl files.
type Ledger struct {
	dir string
}

// New opens (or creates) a journal directory.
func New(dir string) (*Ledger, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Ledger{dir: dir}, nil
}

// NewID derives a stable request id from caller material without logging it.
func NewID(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:16])
}

func (l *Ledger) pathFor(seq int) string {
	return filepath.Join(l.dir, fmt.Sprintf("ledger-%06d.jsonl", seq))
}

// WriteIntent appends and fsyncs the intent. Call this before the response header.
func (l *Ledger) WriteIntent(i Intent) error {
	i.Version = SchemaVersion
	return l.append(i)
}

// WriteResult appends and fsyncs the result after the response ends.
func (l *Ledger) WriteResult(r Result) error {
	r.Version = SchemaVersion
	return l.append(r)
}

func (l *Ledger) append(v any) error {
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(line) > MaxRecordBytes {
		return fmt.Errorf("ledger: record exceeds %d bytes", MaxRecordBytes)
	}
	line = append(line, '\n')
	seq, err := l.currentSeq()
	if err != nil {
		return err
	}
	f, err := os.OpenFile(l.pathFor(seq), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(line); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (l *Ledger) currentSeq() (int, error) {
	files, err := filepath.Glob(filepath.Join(l.dir, "ledger-*.jsonl"))
	if err != nil {
		return 0, err
	}
	if len(files) == 0 {
		return 1, nil
	}
	max := 0
	for _, f := range files {
		var seq int
		if _, err := fmt.Sscanf(filepath.Base(f), "ledger-%06d.jsonl", &seq); err != nil {
			return 0, fmt.Errorf("ledger: unexpected file %q", filepath.Base(f))
		}
		if seq > max {
			max = seq
		}
	}
	return max, nil
}

// Rotate starts a new segment. Callers must have no in-flight intents in the
// old segment; this is checked by Reconcile at startup.
func (l *Ledger) Rotate() error {
	seq, err := l.currentSeq()
	if err != nil {
		return err
	}
	next := l.pathFor(seq + 1)
	f, err := os.OpenFile(next, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return f.Close()
}

// Reconcile reads all segments and pairs intent/result by id. Unknown schema
// versions are moved to quarantine instead of being silently dropped.
func (l *Ledger) Reconcile() ([]Entry, error) {
	return l.readEntries(true)
}

// ReadEntries reads a journal without creating directories or quarantining segments.
func ReadEntries(dir string) ([]Entry, error) {
	return (&Ledger{dir: dir}).readEntries(false)
}

// segmentEndsWithNewline reports whether the segment's final byte terminates a
// record. Reading that one byte is O(1), and the answer is what separates a crash
// fragment (never fsynced, so it never happened) from corruption anywhere else.
func segmentEndsWithNewline(path string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	if info.Size() == 0 {
		return true, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	buf := make([]byte, 1)
	if _, err := f.ReadAt(buf, info.Size()-1); err != nil {
		return false, err
	}
	return buf[0] == '\n', nil
}

func (l *Ledger) readEntries(quarantine bool) ([]Entry, error) {
	directory, err := os.ReadDir(l.dir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, entry := range directory {
		if matched, _ := filepath.Match("ledger-*.jsonl", entry.Name()); matched {
			files = append(files, filepath.Join(l.dir, entry.Name()))
		}
	}
	intents := map[string]Intent{}
	results := map[string]Result{}
	order := []string{}
	for _, file := range files {
		f, err := os.Open(file)
		if err != nil {
			return nil, err
		}
		endsComplete, tailErr := segmentEndsWithNewline(file)
		if tailErr != nil {
			f.Close()
			return nil, tailErr
		}
		// An append-only journal whose last record was interrupted by a crash ends
		// mid-line: the write never reached fsync, so that record never happened.
		// Dropping only that tail is the honest reading; refusing it would make one
		// killed process hide every record written before it. A torn line in the
		// middle is a different thing -- those records did land -- so it still
		// fails closed below.
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), MaxRecordBytes+1)
		var held []byte
		// consume parses one line. Every line except the last is consumed, and the
		// last one only when the segment ended with a newline; a fragment there is
		// the crash tail, which never reached fsync and so never happened.
		consume := func(line []byte) error {
			if len(line) == 0 {
				return nil
			}
			if len(line) > MaxRecordBytes {
				return fmt.Errorf("ledger: oversized record in %s", filepath.Base(file))
			}
			var head struct {
				Version int    `json:"v"`
				ID      string `json:"id"`
				Status  Status `json:"status"`
			}
			if err := json.Unmarshal(line, &head); err != nil {
				return fmt.Errorf("ledger: corrupt record in %s: %w", filepath.Base(file), err)
			}
			if head.Version != SchemaVersion {
				if !quarantine {
					return fmt.Errorf("%w: %d in %s", ErrUnknownVersion, head.Version, filepath.Base(file))
				}
				if err := l.quarantine(file); err != nil {
					return err
				}
				return fmt.Errorf("%w: %d in %s (quarantined)", ErrUnknownVersion, head.Version, filepath.Base(file))
			}
			if head.Status != "" {
				var r Result
				if err := json.Unmarshal(line, &r); err != nil {
					return err
				}
				results[r.ID] = r
				return nil
			}
			var i Intent
			if err := json.Unmarshal(line, &i); err != nil {
				return err
			}
			if _, seen := intents[i.ID]; !seen {
				order = append(order, i.ID)
			}
			intents[i.ID] = i
			return nil
		}
		for sc.Scan() {
			if held != nil {
				if err := consume(held); err != nil {
					f.Close()
					return nil, err
				}
			}
			held = append(held[:0], sc.Bytes()...)
		}
		if err := sc.Err(); err != nil {
			f.Close()
			return nil, err
		}
		if held != nil && endsComplete {
			if err := consume(held); err != nil {
				f.Close()
				return nil, err
			}
		}
		f.Close()
	}
	entries := make([]Entry, 0, len(order))
	for _, id := range order {
		i := intents[id]
		e := Entry{ID: id, RequestID: i.RequestID, Attempt: i.Attempt, Status: StatusInterrupted, AtMS: i.AtMS, Model: i.Model, Upstream: i.Upstream, Token: i.Token,
			Requested: i.Requested, Routing: i.Routing, Tags: i.Tags, Project: i.Project, Account: i.Account, GroupID: i.GroupID}
		if r, ok := results[id]; ok {
			e.Status = r.Status
			e.Usage = r.Usage
			e.ErrorClass = r.ErrorClass
			e.DurationMS = r.DurationMS
		}
		entries = append(entries, e)
	}
	return entries, nil
}

func (l *Ledger) quarantine(file string) error {
	dir := filepath.Join(l.dir, "quarantine")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	dst := filepath.Join(dir, filepath.Base(file)+"."+fmt.Sprint(time.Now().UnixNano()))
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Enforce removes segments older than MaxAge or beyond MaxBytes (oldest first).
func (l *Ledger) Enforce(now time.Time) error {
	files, err := filepath.Glob(filepath.Join(l.dir, "ledger-*.jsonl"))
	if err != nil {
		return err
	}
	sort.Strings(files)
	var total int64
	for _, f := range files {
		info, err := os.Stat(f)
		if err != nil {
			return err
		}
		total += info.Size()
		if now.Sub(info.ModTime()) > MaxAge {
			if err := os.Remove(f); err != nil {
				return err
			}
			total -= info.Size()
		}
	}
	for _, f := range files {
		if total <= MaxBytes {
			break
		}
		info, err := os.Stat(f)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := os.Remove(f); err != nil {
			return err
		}
		total -= info.Size()
	}
	return nil
}

// Export writes a JSONL view of all reconciled entries to w.
func (l *Ledger) Export(w io.Writer) error {
	entries, err := l.Reconcile()
	if err != nil {
		return err
	}
	enc := json.NewEncoder(w)
	for _, e := range entries {
		if err := enc.Encode(e); err != nil {
			return err
		}
	}
	return nil
}
