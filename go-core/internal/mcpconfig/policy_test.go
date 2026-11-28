package mcpconfig

import (
	"encoding/json"
	"os"
	"testing"

	"agentisland.local/core/capabilities"
)

func TestCanBackupMatchesRustConfigurationContract(t *testing.T) {
	data, err := os.ReadFile("testdata/backup-policy.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		Name     string
		Source   string
		Writable bool
	}
	if err := json.Unmarshal(data, &fixtures); err != nil {
		t.Fatal(err)
	}
	if len(fixtures) != 9 {
		t.Fatalf("want 9 Rust fixtures, got %d", len(fixtures))
	}
	for _, fixture := range fixtures {
		t.Run(fixture.Name, func(t *testing.T) {
			parsed, err := capabilities.ParseTOML(fixture.Source)
			if err != nil {
				t.Fatal(err)
			}
			if result := CanBackup(parsed, fixture.Source); result != fixture.Writable {
				t.Fatalf("Go returned %t, Rust returned %t", result, fixture.Writable)
			}
		})
	}
}
