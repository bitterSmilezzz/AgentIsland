package uiassets

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func compareKeys(t *testing.T, want, got any, path string) {
	t.Helper()
	switch wanted := want.(type) {
	case map[string]any:
		actual, ok := got.(map[string]any)
		if !ok {
			t.Fatalf("%s is not an object", path)
		}
		for key, value := range wanted {
			next, present := actual[key]
			if !present {
				t.Fatalf("%s.%s missing from Go demo state", path, key)
			}
			compareKeys(t, value, next, path+"."+key)
		}
	case []any:
		actual, ok := got.([]any)
		if !ok || len(actual) == 0 || len(wanted) == 0 {
			return
		}
		compareKeys(t, wanted[0], actual[0], path+"[0]")
	}
}

func TestDemoStateMatchesRustSchema(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "go-core", "engine", "testdata", "demo-state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	got := demoEngineState("top", "island")
	compareKeys(t, want, got, "state")
}
