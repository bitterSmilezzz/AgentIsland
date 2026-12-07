package sessioncatalog

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/tasks"
)

// seedCodexSession writes one rollout file and returns the home plus the
// session identity the catalog derives from the path.
func seedCodexSession(t *testing.T, body ...string) (string, tasks.Source) {
	t.Helper()
	home := t.TempDir()
	id := "11111111-1111-1111-1111-111111111111"
	dir := filepath.Join(home, "sessions", "2026", "01", "01")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "rollout-2026-01-01T00-00-00-"+id+".jsonl")
	lines := append([]string{`{"type":"session_meta","payload":{"id":"` + id + `"}}`}, body...)
	if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(file))
	return home, tasks.Source{AgentID: "codex", SessionID: fmt.Sprintf("%x", digest)}
}

// refusedUnbound asserts the refusal came from the "not bound" gate rather
// than from a later filesystem miss. The two are different answers to the user:
// "this source is not wired for this event kind" versus "the file is gone".
// Collapsing them let an entry guard be deleted without any test noticing.
func refusedUnbound(t *testing.T, content tasks.Content, where string) {
	t.Helper()
	if content.Available || content.Text != nil {
		t.Fatalf("%s: a body must not be produced: %+v", where, content)
	}
	if content.Notice != "来源事件正文未接入，请在来源工具中查看。" {
		t.Fatalf("%s: expected the not-bound notice, got %q", where, content.Notice)
	}
}

func refusedContent(t *testing.T, content tasks.Content, where string) {
	t.Helper()
	if content.Available || content.Text != nil {
		t.Fatalf("%s: a body must not be produced: %+v", where, content)
	}
	if content.Notice == "" {
		t.Fatalf("%s: the refusal must carry a notice", where)
	}
}

// A body the tool marked private must never be read back, whatever the event
// ref says. The source tool is where a user can see it.
func TestReadCodexArtifactRefusesPrivateBodies(t *testing.T) {
	fixed := time.Unix(1_700_000_000, 0)
	payload := `{"type":"function_call","name":"request_user_input","call_id":"call-1","isSecret":true,"arguments":"{\"questions\":[{\"question\":\"pick one\",\"options\":[\"a\"]}]}"}`
	home, source := seedCodexSession(t, `{"type":"response_item","payload":`+payload+`}`)
	ref := hashArtifactJSON(json.RawMessage(payload))
	content := ReadCodexArtifact(context.Background(), home, source, ref, "answer", fixed.UnixMilli())
	refusedContent(t, content, "private body")
	if strings.Contains(strings.ToLower(content.Notice), "pick one") {
		t.Fatalf("the notice must not quote the private body: %q", content.Notice)
	}
}

// Any read from a home the caller did not configure, or for a source that is
// not codex, or for a kind codex does not produce, is "not bound" — not a
// filesystem search that might pick up an unrelated transcript.
func TestReadCodexArtifactRefusesUnsupportedInputs(t *testing.T) {
	fixed := time.Unix(1_700_000_000, 0)
	cases := []struct {
		name   string
		home   string
		source tasks.Source
		kind   string
	}{
		{"empty home", "", tasks.Source{AgentID: "codex", SessionID: "s"}, "answer"},
		{"another agent", "some-home", tasks.Source{AgentID: "claude", SessionID: "s"}, "answer"},
		{"kind codex never produces", "some-home", tasks.Source{AgentID: "codex", SessionID: "s"}, "plan_approval"},
		{"kind codex never produces either", "some-home", tasks.Source{AgentID: "codex", SessionID: "s"}, "confirmation"},
	}
	for _, tc := range cases {
		content := ReadCodexArtifact(context.Background(), tc.home, tc.source, "ref", tc.kind, fixed.UnixMilli())
		refusedUnbound(t, content, tc.name)
		if content.ReadAtMS != fixed.UnixMilli() {
			t.Errorf("%s: ReadAtMS must come from the caller clock: %d", tc.name, content.ReadAtMS)
		}
	}
}

// The same gates exist on the Claude side, where a plan may only be served from
// inline text or an unexpired capture.
func TestReadClaudeArtifactRefusesUnsupportedInputs(t *testing.T) {
	fixed := time.Unix(1_700_000_000, 0)
	var noCapture ClaudeCapture
	for _, tc := range []struct {
		name   string
		home   string
		source tasks.Source
		kind   string
	}{
		{"empty home", "", tasks.Source{AgentID: "claude", SessionID: "s"}, "answer"},
		{"another agent", "h", tasks.Source{AgentID: "codex", SessionID: "s"}, "answer"},
		// Each kind Claude must refuse is listed separately: narrowing the guard
		// to a subset is only caught by the kind that fell out of it.
		{"kind claude never produces", "h", tasks.Source{AgentID: "claude", SessionID: "s"}, "confirmation"},
		{"kind claude never produces either", "h", tasks.Source{AgentID: "claude", SessionID: "s"}, "failed"},
	} {
		content := ReadClaudeArtifact(context.Background(), tc.home, tc.source, "ref", tc.kind, fixed.UnixMilli(), noCapture)
		refusedUnbound(t, content, tc.name)
	}
}

// An unknown session is reported, never silently empty.
func TestArtifactReadReportsWhyThereIsNoBody(t *testing.T) {
	fixed := time.Unix(1_700_000_000, 0)
	content := ReadCodexArtifact(context.Background(), t.TempDir(), tasks.Source{AgentID: "codex", SessionID: "missing"}, "ref", "answer", fixed.UnixMilli())
	refusedContent(t, content, "missing source")
}
// The allowed kinds must reach the filesystem stage: their answer is "no file"
// rather than "not wired". Without this, narrowing the kind guard to a subset
// silently turns a supported event kind into an unsupported one and only the
// refusal-side cases keep passing.
func TestAllowedKindsReachTheFilesystemStage(t *testing.T) {
	fixed := time.Unix(1_700_000_000, 0)
	empty := t.TempDir()
	var noCapture ClaudeCapture
	codexKinds := []string{"answer", "result_review"}
	for _, kind := range codexKinds {
		content := ReadCodexArtifact(context.Background(), empty, tasks.Source{AgentID: "codex", SessionID: "s"}, "ref", kind, fixed.UnixMilli())
		if content.Notice == "来源事件正文未接入，请在来源工具中查看。" {
			t.Errorf("codex kind %q must be served, but was refused as unbound", kind)
		}
		if content.Notice == "" {
			t.Errorf("codex kind %q: a missing file must still be reported", kind)
		}
	}
	for _, kind := range []string{"answer", "result_review", "plan_approval"} {
		content := ReadClaudeArtifact(context.Background(), empty, tasks.Source{AgentID: "claude", SessionID: "s"}, "ref", kind, fixed.UnixMilli(), noCapture)
		if content.Notice == "来源事件正文未接入，请在来源工具中查看。" {
			t.Errorf("claude kind %q must be served, but was refused as unbound", kind)
		}
		if content.Notice == "" {
			t.Errorf("claude kind %q: a missing file must still be reported", kind)
		}
	}
}
