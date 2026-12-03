//go:build darwin

package plan

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const planSession = "019c6e27-e55b-73d1-87d8-4e01f1f75043"
const planMessage = "019c7714-3b77-74d1-9866-e1f484aae2ab"

type planFixture struct {
	root  string
	path  string
	store *Store
	now   time.Time
}

func newPlanFixture(t *testing.T) *planFixture {
	t.Helper()
	root := filepath.Join(t.TempDir(), "projects")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, planSession+".jsonl")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewStore()
	if err := store.Enable([]string{root}); err != nil {
		t.Fatal(err)
	}
	return &planFixture{root: root, path: path, store: store, now: time.Now()}
}

func (f *planFixture) payload(id string, body string) []byte {
	document := map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "ExitPlanMode",
		"session_id":      planSession,
		"tool_use_id":     id,
		"transcript_path": f.path,
		"tool_input":      map[string]any{"plan": body, "planFilePath": "/never/read/this.md"},
		"cwd":             "/ignored",
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		panic(err)
	}
	return encoded
}

func (f *planFixture) document(id string) (map[string]any, map[string]any) {
	tool := map[string]any{"type": "tool_use", "id": id, "name": "ExitPlanMode", "input": map[string]any{}}
	document := map[string]any{
		"type":        "assistant",
		"uuid":        planMessage,
		"sessionId":   planSession,
		"isSidechain": false,
		"message":     map[string]any{"content": []any{tool}},
	}
	return document, tool
}

func TestPlanStoreRequiresSelectedExactEvent(t *testing.T) {
	fixture := newPlanFixture(t)
	closed := NewStore()
	if _, err := closed.Ingest(fixture.payload("p", "对应方案"), fixture.now); err != ErrorDisabled {
		t.Fatalf("closed store: %v", err)
	}
	if receipt, err := fixture.store.Ingest(fixture.payload("p", "对应方案"), fixture.now); err != nil || receipt != ReceiptCaptured {
		t.Fatalf("capture: %v %v", receipt, err)
	}
	document, tool := fixture.document("p")
	if _, _, ok := fixture.store.ReadBound(fixture.path, document, tool, "0000", fixture.now); ok {
		t.Fatalf("unbound read returned a body")
	}
	reference, ok := fixture.store.BindSelected(fixture.path, document, tool, fixture.now)
	if !ok || len(reference) != 64 {
		t.Fatalf("bind: %q %v", reference, ok)
	}
	body, _, ok := fixture.store.ReadBound(fixture.path, document, tool, reference, fixture.now)
	if !ok || body != "对应方案" {
		t.Fatalf("read: %q %v", body, ok)
	}
	fixture.store.Disable()
	if _, _, ok := fixture.store.ReadBound(fixture.path, document, tool, reference, fixture.now); ok {
		t.Fatalf("disabled store returned a body")
	}
	if fixture.store.Len() != 0 {
		t.Fatalf("disable kept %d entries", fixture.store.Len())
	}
}
func TestPlanStoreRejectsOtherEventsAndDuplicateKeys(t *testing.T) {
	fixture := newPlanFixture(t)
	document := map[string]any{"hook_event_name": "PostToolUse", "tool_name": "ExitPlanMode"}
	encoded, _ := json.Marshal(document)
	if _, err := fixture.store.Ingest(encoded, fixture.now); err != ErrorInvalid {
		t.Fatalf("other event: %v", err)
	}
	document = map[string]any{"hook_event_name": "PreToolUse", "tool_name": "AskUserQuestion"}
	encoded, _ = json.Marshal(document)
	if _, err := fixture.store.Ingest(encoded, fixture.now); err != ErrorInvalid {
		t.Fatalf("other tool: %v", err)
	}
	for _, raw := range []string{
		`{"tool_name":"ExitPlanMode","tool_name":"AskUserQuestion"}`,
		`{"tool_input":{"plan":"a","plan":"b"}}`,
	} {
		if _, err := fixture.store.Ingest([]byte(raw), fixture.now); err != ErrorInvalid {
			t.Fatalf("duplicate key accepted: %v", err)
		}
	}
	if _, err := fixture.store.Ingest(make([]byte, MaxInput+1), fixture.now); err != ErrorInvalid {
		t.Fatalf("oversized input accepted")
	}
}

func TestPlanStoreRefusesBlankBodies(t *testing.T) {
	fixture := newPlanFixture(t)
	for _, input := range []map[string]any{
		{},
		{"planFilePath": "/never/read/this.md"},
		{"plan": ""},
		{"plan": " \n\t"},
		{"plan": nil},
		{"plan": 42},
	} {
		payload := map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "ExitPlanMode",
			"session_id":      planSession,
			"tool_use_id":     "p",
			"transcript_path": fixture.path,
			"tool_input":      input,
		}
		encoded, _ := json.Marshal(payload)
		if _, err := fixture.store.Ingest(encoded, fixture.now); err != ErrorInvalid {
			t.Fatalf("blank body accepted: %v", err)
		}
	}
	if fixture.store.Len() != 0 {
		t.Fatalf("invalid payloads left %d entries", fixture.store.Len())
	}
}

func TestPlanStoreKeepsPrivateBodiesOutAndRevokesOldReference(t *testing.T) {
	fixture := newPlanFixture(t)
	if _, err := fixture.store.Ingest(fixture.payload("p", "公开方案"), fixture.now); err != nil {
		t.Fatal(err)
	}
	document, tool := fixture.document("p")
	reference, _ := fixture.store.BindSelected(fixture.path, document, tool, fixture.now)
	private := map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "ExitPlanMode",
		"session_id":      planSession,
		"tool_use_id":     "p",
		"transcript_path": fixture.path,
		"tool_input":      map[string]any{"plan": "临时私密正文", "isSecret": true},
	}
	encoded, _ := json.Marshal(private)
	if _, err := fixture.store.Ingest(encoded, fixture.now); err != ErrorPrivate {
		t.Fatalf("private body: %v", err)
	}
	if _, _, ok := fixture.store.ReadBound(fixture.path, document, tool, reference, fixture.now); ok {
		t.Fatalf("private body kept the old reference readable")
	}
}

func TestPlanStoreReplayDoesNotExtendTTLAndConflictRevokes(t *testing.T) {
	fixture := newPlanFixture(t)
	if _, err := fixture.store.Ingest(fixture.payload("p", "首版"), fixture.now); err != nil {
		t.Fatal(err)
	}
	document, tool := fixture.document("p")
	reference, _ := fixture.store.BindSelected(fixture.path, document, tool, fixture.now)
	fixture.now = fixture.now.Add(TTL - time.Second)
	if receipt, err := fixture.store.Ingest(fixture.payload("p", "首版"), fixture.now); err != nil || receipt != ReceiptDuplicate {
		t.Fatalf("replay: %v %v", receipt, err)
	}
	fixture.now = fixture.now.Add(time.Second)
	// Exactly at the deadline the body is gone: remaining == 0 must refuse.
	if _, _, ok := fixture.store.ReadBound(fixture.path, document, tool, reference, fixture.now); ok {
		t.Fatalf("capture readable at the TTL boundary")
	}
	fixture.now = fixture.now.Add(time.Second)
	if _, _, ok := fixture.store.ReadBound(fixture.path, document, tool, reference, fixture.now); ok {
		t.Fatalf("expired capture still readable")
	}
	if _, err := fixture.store.Ingest(fixture.payload("p", "首版"), fixture.now); err != nil {
		t.Fatal(err)
	}
	reference, _ = fixture.store.BindSelected(fixture.path, document, tool, fixture.now)
	if _, err := fixture.store.Ingest(fixture.payload("p", "冲突版"), fixture.now); err != ErrorConflict {
		t.Fatalf("conflict: %v", err)
	}
	if _, _, ok := fixture.store.ReadBound(fixture.path, document, tool, reference, fixture.now); ok {
		t.Fatalf("conflict kept the old reference readable")
	}
}

// Physical identity must fail closed when the platform cannot supply device and
// inode: two zero-valued identities would otherwise compare equal, so a same-path
// replacement would look like the captured file.
func TestUnverifiableFileIdentityIsRefusedNotCompared(t *testing.T) {
	if (fileIdentity{createdSec: 1}).verifiable() {
		t.Fatal("an all-zero identity claimed to be verifiable")
	}
	namespace := []fileIdentity{{createdSec: 1}}
	if (sourceIdentity{pathHash: "h", namespace: namespace, file: fileIdentity{createdSec: 1}}).verifiable() {
		t.Fatal("a source with zero file identity claimed to be verifiable")
	}
	verified := sourceIdentity{pathHash: "h", namespace: []fileIdentity{{device: 1, inode: 1, createdSec: 1}}, file: fileIdentity{device: 1, inode: 1, createdSec: 1}}
	if !verified.verifiable() {
		t.Fatal("a fully identified source was refused")
	}
}

func TestPlanCaptureSurvivesTranscriptAppendWithStableIdentity(t *testing.T) {
	fixture := newPlanFixture(t)
	if _, err := fixture.store.Ingest(fixture.payload("p", "公开方案"), fixture.now); err != nil {
		t.Fatal(err)
	}
	document, tool := fixture.document("p")
	file, err := os.OpenFile(fixture.path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	row, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(append(row, '\n')); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	changed := time.Now().Add(time.Hour)
	if err := os.Chtimes(fixture.path, changed, changed); err != nil {
		t.Fatal(err)
	}
	reference, ok := fixture.store.BindSelected(fixture.path, document, tool, fixture.now)
	if !ok {
		t.Fatal("append changed the capture's file identity")
	}
	if text, _, ok := fixture.store.ReadBound(fixture.path, document, tool, reference, fixture.now); !ok || text != "公开方案" {
		t.Fatal("append broke the bound capture")
	}
}

func TestPlanStoreRequiresMainMessageAndFileIdentity(t *testing.T) {
	fixture := newPlanFixture(t)
	if _, err := fixture.store.Ingest(fixture.payload("p", "方案"), fixture.now); err != nil {
		t.Fatal(err)
	}
	document, tool := fixture.document("p")
	child := map[string]any{}
	for key, value := range document {
		child[key] = value
	}
	child["isSidechain"] = true
	if _, ok := fixture.store.BindSelected(fixture.path, child, tool, fixture.now); ok {
		t.Fatalf("sidechain bound a capture")
	}
	if _, ok := fixture.store.BindSelected(fixture.path, document, map[string]any{"type": "tool_use", "id": "p", "name": "ExitPlanMode", "input": map[string]any{"different": 1}}, fixture.now); ok {
		t.Fatalf("altered input bound a capture")
	}
	reference, ok := fixture.store.BindSelected(fixture.path, document, tool, fixture.now)
	if !ok {
		t.Fatalf("bind failed")
	}
	reused := map[string]any{}
	for key, value := range document {
		reused[key] = value
	}
	reused["uuid"] = "019c6e27-e55b-73d1-87d8-4e01f1f75044"
	if _, ok := fixture.store.BindSelected(fixture.path, reused, tool, fixture.now); ok {
		t.Fatalf("reused message id bound a capture")
	}
	if err := os.Rename(fixture.path, filepath.Join(fixture.root, "old.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fixture.path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := fixture.store.ReadBound(fixture.path, document, tool, reference, fixture.now); ok {
		t.Fatalf("replaced file kept the body readable")
	}
}

func TestPlanStoreRejectsSourcesOutsideTheRoot(t *testing.T) {
	fixture := newPlanFixture(t)
	outside := filepath.Join(t.TempDir(), planSession+".jsonl")
	if err := os.WriteFile(outside, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "ExitPlanMode",
		"session_id":      planSession,
		"tool_use_id":     "p",
		"transcript_path": outside,
		"tool_input":      map[string]any{"plan": "方案"},
	}
	encoded, _ := json.Marshal(payload)
	if _, err := fixture.store.Ingest(encoded, fixture.now); err != ErrorSource {
		t.Fatalf("outside root: %v", err)
	}
	wrong := map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "ExitPlanMode",
		"session_id":      planSession,
		"tool_use_id":     "p",
		"transcript_path": filepath.Join(fixture.root, "different.jsonl"),
		"tool_input":      map[string]any{"plan": "方案"},
	}
	encoded, _ = json.Marshal(wrong)
	if _, err := fixture.store.Ingest(encoded, fixture.now); err != ErrorSource {
		t.Fatalf("wrong name: %v", err)
	}
	if err := os.Chmod(fixture.path, 0o666); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.store.Ingest(fixture.payload("p", "方案"), fixture.now); err != ErrorSource {
		t.Fatalf("writable file: %v", err)
	}
	if err := os.Chmod(fixture.path, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.store.Ingest(fixture.payload("p", "方案"), fixture.now); err != nil {
		t.Fatalf("normal file refused: %v", err)
	}
}
