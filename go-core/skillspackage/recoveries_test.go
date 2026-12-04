package skillspackage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fixtureID = "11111111-1111-4111-8111-111111111111"

func fixtureTree(t *testing.T, root string) (string, error) {
	t.Helper()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(root, "SKILL.md"), []byte("---\nname: fixture\n---\n"), 0o600); err != nil {
		return "", err
	}
	tree, err := Scan(root)
	if err != nil {
		return "", err
	}
	return tree.Revision, nil
}

func writeReceipt(t *testing.T, records, id string, receipt Receipt) {
	t.Helper()
	directory := filepath.Join(records, id)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "receipt.json"), encoded, 0o600); err != nil {
		t.Fatal(err)
	}
}

func expectedRevision(id string, live, kept *string) string {
	return sha256Hex(id + "\nCodex\n" + debugOption(live) + "\n" + debugOption(kept))
}

func TestRecoveriesDeriveAppliedStateAndRevision(t *testing.T) {
	if !platformGate(t) {
		return
	}
	home := t.TempDir()
	livePath := filepath.Join(home, ".agents", "skills", "fixture")
	before, err := fixtureTree(t, livePath)
	if err != nil {
		t.Fatal(err)
	}
	_ = before
	records := filepath.Join(home, ".agents", ".agentisland-skill-installs")
	if err := os.MkdirAll(records, 0o700); err != nil {
		t.Fatal(err)
	}
	after := ""
	{
		tree, scanErr := Scan(livePath)
		if scanErr != nil {
			t.Fatal(scanErr)
		}
		after = tree.Revision
	}
	now := time.Now().UnixMilli()
	writeReceipt(t, records, fixtureID, Receipt{Schema: 1, ID: fixtureID, Name: "fixture", CreatedMS: now, After: after, Target: ToolCodex})
	store := NewStore(home)
	rows, err := store.Recoveries()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].State != "applied" || rows[0].Notice != "可将本次安装移回保留目录" {
		t.Fatalf("rows: %+v", rows)
	}
	if rows[0].Revision != expectedRevision(fixtureID, &after, nil) {
		t.Fatalf("revision: %s", rows[0].Revision)
	}
	if rows[0].Target == nil || *rows[0].Target != ToolCodex {
		t.Fatalf("target: %+v", rows[0])
	}
}

func TestRecoveriesStayInactiveUntilTheLiveTreeComesBack(t *testing.T) {
	if !platformGate(t) {
		return
	}
	home := t.TempDir()
	livePath := filepath.Join(home, ".agents", "skills", "fixture")
	after, err := fixtureTree(t, livePath)
	if err != nil {
		t.Fatal(err)
	}
	records := filepath.Join(home, ".agents", ".agentisland-skill-installs")
	if err := os.MkdirAll(records, 0o700); err != nil {
		t.Fatal(err)
	}
	writeReceipt(t, records, fixtureID, Receipt{Schema: 1, ID: fixtureID, Name: "fixture", CreatedMS: 1, After: after, Target: ToolCodex})
	if err := os.Rename(livePath, filepath.Join(records, fixtureID, "package")); err != nil {
		t.Fatal(err)
	}
	store := NewStore(home)
	rows, err := store.Recoveries()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].State != "inactive" {
		t.Fatalf("rows: %+v", rows)
	}
	if rows[0].Revision != expectedRevision(fixtureID, nil, &after) {
		t.Fatalf("revision: %s", rows[0].Revision)
	}
}

func TestRecoveriesReportConflictsAndUnknownRecords(t *testing.T) {
	if !platformGate(t) {
		return
	}
	home := t.TempDir()
	livePath := filepath.Join(home, ".agents", "skills", "fixture")
	after, err := fixtureTree(t, livePath)
	if err != nil {
		t.Fatal(err)
	}
	records := filepath.Join(home, ".agents", ".agentisland-skill-installs")
	if err := os.MkdirAll(records, 0o700); err != nil {
		t.Fatal(err)
	}
	writeReceipt(t, records, fixtureID, Receipt{Schema: 1, ID: fixtureID, Name: "fixture", CreatedMS: 5, After: after, Target: ToolCodex})
	if err := os.WriteFile(filepath.Join(livePath, "extra.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(records, "not-a-uuid"), 0o700); err != nil {
		t.Fatal(err)
	}
	rows, err := NewStore(home).Recoveries()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows: %+v", rows)
	}
	if rows[0].State != "conflict" || rows[0].Notice == "" {
		t.Fatalf("conflict: %+v", rows[0])
	}
	if rows[1].State != "unreadable" || rows[1].ID != "" || rows[1].Target != nil {
		t.Fatalf("unreadable: %+v", rows[1])
	}
}

func TestRecoveriesRefuseInvalidReceipts(t *testing.T) {
	if !platformGate(t) {
		return
	}
	home := t.TempDir()
	records := filepath.Join(home, ".agents", ".agentisland-skill-installs")
	if err := os.MkdirAll(records, 0o700); err != nil {
		t.Fatal(err)
	}
	writeReceipt(t, records, fixtureID, Receipt{Schema: 2, ID: fixtureID, Name: "fixture", CreatedMS: 1, After: strings.Repeat("a", 64), Target: ToolCodex})
	rows, err := NewStore(home).Recoveries()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].State != "unreadable" || rows[0].ID != fixtureID {
		t.Fatalf("invalid receipt: %+v", rows)
	}
}
