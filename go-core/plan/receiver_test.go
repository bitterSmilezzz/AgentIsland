//go:build darwin

package plan

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newReceiverFixture(t *testing.T) (*Receiver, *Store, string) {
	t.Helper()
	base, err := os.MkdirTemp("/tmp", "aisl-plan-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	dir := filepath.Join(base, "receiver")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "projects")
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
	receiver, err := StartReceiver(dir, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { receiver.Stop() })
	return receiver, store, path
}

func receiverPayload(path string) []byte {
	document := map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "ExitPlanMode",
		"session_id":      planSession,
		"tool_use_id":     "p",
		"transcript_path": path,
		"tool_input":      map[string]any{"plan": "方案"},
	}
	encoded, _ := json.Marshal(document)
	return encoded
}

func TestReceiverAcceptsOneFrameFromTheSameUser(t *testing.T) {
	receiver, store, path := newReceiverFixture(t)
	if err := SendFrame(receiver.path, receiverPayload(path), time.Second); err != nil {
		t.Fatalf("send: %v", err)
	}
	if store.Len() != 1 {
		t.Fatalf("capture count: %d", store.Len())
	}
}

func TestReceiverRejectsEmptyOrOversizedFrames(t *testing.T) {
	receiver, _, _ := newReceiverFixture(t)
	for _, frame := range [][]byte{{0, 0, 0, 0}, {0, 8, 0, 1}} {
		connection, err := net.Dial("unix", receiver.path)
		if err != nil {
			t.Fatal(err)
		}
		_ = connection.SetDeadline(time.Now().Add(time.Second))
		if _, err := connection.Write(frame); err != nil {
			t.Fatal(err)
		}
		ack := make([]byte, 1)
		if _, err := connection.Read(ack); err != nil {
			t.Fatal(err)
		}
		connection.Close()
		if ack[0] != 1 {
			t.Fatalf("invalid frame was accepted: %v", ack)
		}
	}
}

// The revocation path must be exercised through the receiver, not only by
// calling the store directly: the receiver is what a real hook reaches, and it
// is the path that lost its copy-and-restore transaction.
func TestReceiverRevokesTheOldReferenceOnAConflictingPayload(t *testing.T) {
	receiver, store, path := newReceiverFixture(t)
	if err := SendFrame(receiver.path, receiverPayload(path), time.Second); err != nil {
		t.Fatalf("first frame: %v", err)
	}
	document := map[string]any{
		"type":        "assistant",
		"isSidechain": false,
		"uuid":        "123e4567-e89b-12d3-a456-426614174000",
		"sessionId":   planSession,
		"message":     map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": "p", "name": "ExitPlanMode", "input": map[string]any{"plan": ""}}}},
	}
	tool := document["message"].(map[string]any)["content"].([]any)[0].(map[string]any)
	reference, ok := store.BindSelected(path, document, tool, time.Now())
	if !ok {
		t.Fatal("first capture did not bind")
	}
	conflicting := map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "ExitPlanMode",
		"session_id":      planSession,
		"tool_use_id":     "p",
		"transcript_path": path,
		"tool_input":      map[string]any{"plan": "冲突版本"},
	}
	encoded, err := json.Marshal(conflicting)
	if err != nil {
		t.Fatal(err)
	}
	if err := SendFrame(receiver.path, encoded, time.Second); err == nil {
		t.Fatal("a conflicting payload was acknowledged")
	}
	if _, _, ok := store.ReadBound(path, document, tool, reference, time.Now()); ok {
		t.Fatal("a conflicting payload left the previous reference readable")
	}
}

func TestReceiverStopRemovesSocket(t *testing.T) {
	receiver, _, _ := newReceiverFixture(t)
	path := receiver.path
	if err := receiver.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("socket still present: %v", err)
	}
}
