package prompts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func instructionFixture(t *testing.T) (string, InstructionStore, InstructionStore) {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	root := t.TempDir()
	library := filepath.Join(root, "prompts.v1.json")
	codex := InstructionStore{library: library, target: filepath.Join(root, ".codex", "AGENTS.md"), backups: filepath.Join(root, "instruction-backups")}
	claude := InstructionStore{library: library, target: filepath.Join(root, ".claude", "CLAUDE.md"), backups: filepath.Join(root, "instruction-backups", "claude")}
	return root, codex, claude
}

func seedInstruction(t *testing.T, store InstructionStore) (string, uint64) {
	t.Helper()
	list, err := (Store{library: store.library}).Save(nil, Draft{Name: "Review", Body: "# Review\nExplain risks and test results.\n"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return list.Items[0].ID, list.Revision
}

func TestInstructionPreviewAndApplyMatchesRustSemantics(t *testing.T) {
	root, codex, claude := instructionFixture(t)
	id, revision := seedInstruction(t, codex)
	codexPlan, err := codex.Preview(id, revision)
	if err != nil {
		t.Fatal(err)
	}
	claudePlan, err := claude.Preview(id, revision)
	if err != nil {
		t.Fatal(err)
	}
	if codexPlan.PlanID == claudePlan.PlanID {
		t.Fatal("clients share the plan identity")
	}
	if !strings.Contains(codexPlan.Scope, "Codex") || !strings.Contains(claudePlan.Scope, "Claude") {
		t.Fatalf("scope text: %q / %q", codexPlan.Scope, claudePlan.Scope)
	}
	// A plan from one client cannot publish onto the other.
	if _, err := claude.Apply(id, revision, codexPlan.PlanID); err == nil {
		t.Fatal("cross-client plan accepted")
	}
	if _, err := os.Stat(claude.target); !os.IsNotExist(err) {
		t.Fatalf("claude target exists before apply: %v", err)
	}
	applied, err := codex.Apply(id, revision, codexPlan.PlanID)
	if err != nil {
		t.Fatal(err)
	}
	if !applied.Verified {
		t.Fatalf("not verified: %+v", applied)
	}
	body, err := os.ReadFile(codex.target)
	if err != nil || !strings.Contains(string(body), "Explain risks") {
		t.Fatalf("target body: %q %v", body, err)
	}
	backups, err := Backups(codex.backups)
	if err != nil || len(backups) != 1 {
		t.Fatalf("backups: %+v %v", backups, err)
	}
	// The backup holds the pre-apply empty body; restoring rewinds to it.
	restore, err := codex.PreviewRestore(backups[0].Name)
	if err != nil {
		t.Fatal(err)
	}
	if restore.Before != "# Review\nExplain risks and test results.\n" || restore.After != "" {
		t.Fatalf("restore plan: %+v", restore)
	}
	if _, err := codex.Restore(backups[0].Name, restore.PlanID); err != nil {
		t.Fatal(err)
	}
	body, err = os.ReadFile(codex.target)
	if err != nil || string(body) != "" {
		t.Fatalf("restored body: %q %v", body, err)
	}
	// A plan id from before the restore is stale.
	if _, err := codex.Apply(id, revision, codexPlan.PlanID); err == nil {
		t.Fatal("stale plan accepted after restore")
	}
	_ = root
}

func TestInstructionRefusesOverrideAndCustomClaudeDir(t *testing.T) {
	root, codex, _ := instructionFixture(t)
	id, revision := seedInstruction(t, codex)
	if err := os.MkdirAll(filepath.Join(root, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".codex", "AGENTS.override.md"), []byte("Override"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := codex.Preview(id, revision); err == nil || !strings.Contains(err.Error(), "AGENTS.override.md") {
		t.Fatalf("override not refused: %v", err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "/tmp/claude-custom")
	if _, err := ForClient(filepath.Join(root, "prompts.v1.json"), ClientClaude, root); err == nil {
		t.Fatal("custom claude dir accepted")
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	// Stale library revision is refused before any file read.
	if _, err := codex.Preview(id, revision-1); err == nil {
		t.Fatal("stale library revision accepted")
	}
	// The override refusal above happened before any target read; remove it so
	// the identical-content check can run cleanly.
	if err := os.Remove(filepath.Join(root, ".codex", "AGENTS.override.md")); err != nil {
		t.Fatal(err)
	}
	plan, err := codex.Preview(id, revision)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(codex.target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codex.target, []byte(plan.After), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := codex.Apply(id, revision, plan.PlanID); err == nil || !strings.Contains(err.Error(), "相同") {
		t.Fatalf("identical content accepted: %v", err)
	}
}

func TestInstructionPublishRejectsConcurrentTargetChange(t *testing.T) {
	_, codex, _ := instructionFixture(t)
	id, revision := seedInstruction(t, codex)
	plan, err := codex.Preview(id, revision)
	if err != nil {
		t.Fatal(err)
	}
	// A publish whose target moved after preview must refuse, keeping the backup.
	if err := os.MkdirAll(filepath.Dir(codex.target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codex.target, []byte("changed concurrently"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := codex.Apply(id, revision, plan.PlanID); err == nil {
		t.Fatal("concurrent change accepted")
	}
}
