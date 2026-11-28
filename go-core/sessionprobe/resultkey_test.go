package sessionprobe

import (
	"encoding/json"
	"os"
	"testing"
)

func fixtureDoc() map[string]any {
	return map[string]any{
		"type":        "assistant",
		"uuid":        "123e4567-e89b-12d3-a456-426614174000",
		"isSidechain": false,
		"message": map[string]any{
			"role":        "assistant",
			"stop_reason": "end_turn",
			"content":     []any{map[string]any{"type": "text", "text": "done"}},
		},
	}
}

func TestClaudeResultEventRefMatchesRust(t *testing.T) {
	data, err := os.ReadFile("testdata/claude_result.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture map[string]any
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	want, _ := fixture["event_ref"].(string)
	ref, ok := ClaudeResultEventRef(fixtureDoc())
	if !ok || ref != want {
		t.Fatalf("ref=%q ok=%v want=%q", ref, ok, want)
	}
}

func TestClaudeResultEventRefRejectsUnfinished(t *testing.T) {
	cases := map[string]func(map[string]any){
		"tool use block": func(doc map[string]any) {
			doc["message"].(map[string]any)["content"] = []any{map[string]any{"type": "tool_use"}}
		},
		"sidechain":         func(doc map[string]any) { doc["isSidechain"] = true },
		"missing sidechain": func(doc map[string]any) { delete(doc, "isSidechain") },
		"nil uuid":          func(doc map[string]any) { doc["uuid"] = "00000000-0000-0000-0000-000000000000" },
		"uppercase uuid":    func(doc map[string]any) { doc["uuid"] = "123E4567-E89B-12D3-A456-426614174000" },
		"tool use stop":     func(doc map[string]any) { doc["message"].(map[string]any)["stop_reason"] = "tool_use" },
		"empty text": func(doc map[string]any) {
			doc["message"].(map[string]any)["content"] = []any{map[string]any{"type": "text", "text": " "}}
		},
	}
	for name, mutate := range cases {
		doc := fixtureDoc()
		mutate(doc)
		if ref, ok := ClaudeResultEventRef(doc); ok || ref != "" {
			t.Fatalf("%s: unexpectedly accepted %q", name, ref)
		}
	}
}
