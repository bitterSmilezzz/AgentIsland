package agents

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestBuiltinProfilesMatchRust(t *testing.T) {
	data, err := os.ReadFile("testdata/profiles.json")
	if err != nil {
		t.Fatal(err)
	}
	var want []AgentProfile
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	got := BuiltinProfiles()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("profile drift: got %d want %d", len(got), len(want))
	}
}

func TestKnownToolRequiresDesktopBundle(t *testing.T) {
	if !KnownTool("dim") || !KnownTool("codex") {
		t.Fatal("desktop profiles must be known")
	}
	if KnownTool("unknown") {
		t.Fatal("unknown tool accepted")
	}
	builtin := BuiltinProfiles()
	builtin[0].Name = "mutated"
	if BuiltinProfiles()[0].Name == "mutated" {
		t.Fatal("registry copy is shared")
	}
}
