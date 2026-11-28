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
