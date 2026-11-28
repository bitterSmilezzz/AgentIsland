package tasks

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestNavigationSourceMatchesRustResolution(t *testing.T) {
	golden, err := os.ReadFile("testdata/navigation.json")
	if err != nil {
		t.Fatal(err)
	}
	var want [][]json.RawMessage
	if err := json.Unmarshal(golden, &want); err != nil {
		t.Fatalf("golden does not decode: %v", err)
	}
	data := parityDocument(t)
	for _, tuple := range want {
		var name string
		var resolved Source
		if json.Unmarshal(tuple[0], &name) != nil || json.Unmarshal(tuple[1], &resolved) != nil {
			t.Fatalf("tuple does not decode: %v", name)
		}
		runID, artifactID := "", ""
		switch name {
		case "historical run":
			runID = data.Runs[0].ID
		case "via artifact":
			artifactID = data.Artifacts[0].ID
		}
		source, err := data.NavigationSource(data.Tasks[0].ID, runID, artifactID, data.Revision)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !sameNavigationSource(*source, resolved) {
			t.Fatalf("%s: got %+v want %+v", name, source, resolved)
		}
	}
}

func TestNavigationSourceRefusesChangedOwnership(t *testing.T) {
	for _, change := range []string{"stale revision", "missing task", "missing artifact", "foreign run", "unknown run", "run without source", "task without source", "foreign artifact run"} {
		t.Run(change, func(t *testing.T) {
			data := parityDocument(t)
			taskID, runID, artifactID, revision := data.Tasks[0].ID, "", "", data.Revision
			switch change {
			case "stale revision":
				revision++
			case "missing task":
				taskID = "9" + taskID[1:]
			case "missing artifact":
				artifactID = "9" + data.Artifacts[0].ID[1:]
			case "foreign run":
				data.Runs[1].TaskID = "88888888-8888-4888-8888-888888888888"
				runID = data.Runs[1].ID
			case "unknown run":
				runID = "9" + data.Runs[0].ID[1:]
			case "run without source":
				data.Runs[0].Source = nil
				runID = data.Runs[0].ID
			case "task without source":
				data.Tasks[0].Source = nil
			case "foreign artifact run":
				data.Artifacts[0].RunID = data.Runs[0].ID
				artifactID = data.Artifacts[0].ID
				runID = data.Runs[1].ID
			}
			_, err := data.NavigationSource(taskID, runID, artifactID, revision)
			if err == nil {
				t.Fatalf("accepted %s", change)
			}
			var taskErr Error
			if !errors.As(err, &taskErr) {
				t.Fatalf("expected task error, got %v", err)
			}
			want := map[string]string{
				"stale revision": "conflict", "missing task": "not_found", "missing artifact": "not_found",
				"foreign run": "source_mismatch", "unknown run": "source_mismatch", "run without source": "source_missing",
				"task without source": "source_missing", "foreign artifact run": "source_mismatch",
			}[change]
			if taskErr.Code != want {
				t.Fatalf("%s: got code %s (%s)", change, taskErr.Code, taskErr.Message)
			}
		})
	}
}

// parityDocument mirrors the Rust wire contract fixture for navigation tests.
func parityDocument(t *testing.T) Data {
	t.Helper()
	payload, err := os.ReadFile("testdata/tasks.json")
	if err != nil {
		var document Data
		document.Revision = 7
		source := &Source{AgentID: "claude", SessionID: strings.Repeat("a", 64)}
		data := Data{
			SchemaVersion: 1, Revision: 7, Projects: []Project{{ID: "6ba7b810-9dad-11d1-80b4-00c04fd430c8", Name: "产品"}, {ID: "9f2c4a1e-1111-4a2b-9c3d-5e6f7a8b9c0d", Name: "前端", Dependencies: []string{"6ba7b810-9dad-11d1-80b4-00c04fd430c8"}}},
			Tasks:         []Task{{ID: "11111111-1111-4111-8111-111111111111", Title: "整理发布清单", ProjectID: strPtr("9f2c4a1e-1111-4a2b-9c3d-5e6f7a8b9c0d"), Source: source, CurrentRunID: strPtr("22222222-2222-4222-8222-222222222222"), CreatedMS: 1_700_000_000_000, UpdatedMS: 1_700_000_100_000, Revision: 3}},
			Runs:          []Run{{Source: source, ID: "22222222-2222-4222-8222-222222222222", TaskID: "11111111-1111-4111-8111-111111111111", Status: "ready", StartedMS: 1_700_000_000_000, FinishedMS: ptrInt64(1_700_000_100_000), Revision: 2}, {Source: &Source{AgentID: "claude", SessionID: strings.Repeat("b", 64)}, ID: "77777777-7777-4777-8777-777777777777", TaskID: "11111111-1111-4111-8111-111111111111", Status: "ready", StartedMS: 1_700_000_200_000, Revision: 1}},
			Artifacts:     []Artifact{{ID: "44444444-4444-4444-8444-444444444444", LogicalID: strPtr("44444444-4444-4444-8444-444444444444"), RunID: "22222222-2222-4222-8222-222222222222", Title: "发布清单", Revision: 1, Kind: "result_review", LocalContent: &LocalArtifactContentRef{SHA256: strings.Repeat("b", 64), Bytes: 128}}},
			EventReceipts: []Receipt{{Source: *source, Fingerprint: "fp-1", RunID: "22222222-2222-4222-8222-222222222222"}},
		}
		if err := document.Validate(); err != nil {
			t.Fatalf("parity fixture invalid: %v", err)
		}
		return data
	}
	var decoded Data
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func ptrInt64(value int64) *int64 { return &value }

func sameNavigationSource(a, b Source) bool {
	return a.AgentID == b.AgentID && a.SessionID == b.SessionID
}

func writeTasks(path string, data Data) error {
	payload, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return os.WriteFile(path, payload, 0o600)
}
