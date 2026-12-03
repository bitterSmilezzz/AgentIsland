package events

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsLedgerPublishesWithAProtectedOwnerACL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notify-ledger.json")
	if err := writeLedger(path, ledgerPayload{SchemaVersion: ledgerSchema, Identities: []string{"first"}}); err != nil {
		t.Fatal(err)
	}
	if err := writeLedger(path, ledgerPayload{SchemaVersion: ledgerSchema, Identities: []string{"second"}}); err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !owner.Equals(user.User.Sid) {
		t.Fatalf("published ledger owner must be the current user: %v", err)
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("published ledger DACL must be protected from inheritance: %v", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil || dacl.AceCount != 1 {
		t.Fatalf("published ledger must have exactly one access entry: %v", err)
	}
	payload, err := readLedger(path)
	if err != nil || payload == nil || len(payload.Identities) != 1 || payload.Identities[0] != "second" {
		t.Fatalf("replacement ledger must be readable with its new identity: %+v, %v", payload, err)
	}
}

func TestWindowsLedgerRejectsAnEveryoneReadGrant(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notify-ledger.json")
	if err := writeLedger(path, ledgerPayload{SchemaVersion: ledgerSchema, Identities: []string{"one"}}); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")(A;;FR;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	queue := NewQueue()
	t.Cleanup(func() { queue.ClosePersistence(time.Second) })
	if err := queue.EnablePersistence(path); !errors.Is(err, errUnsafeLedgerFile) {
		t.Fatalf("ledger access granted to Everyone must be refused: %v", err)
	}
	if err := queue.Push(Event{ID: "two", AgentID: "codex", EventType: "completed"}); err != nil {
		t.Fatal(err)
	}
	if status := queue.PersistenceStatus(); !status.Blocked || status.Generation != 0 {
		t.Fatalf("unsafe ledger must not schedule a replacement: %+v", status)
	}
	body, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(body, original) {
		t.Fatalf("unsafe ledger must retain its original bytes: %v", err)
	}
}
