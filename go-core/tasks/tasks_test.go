package tasks

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestTaskDocumentMatchesTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/tasks.json")
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	var decoded Data
	decoder := json.NewDecoder(bytes.NewReader(want))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decoded); err != nil {
		t.Fatalf("golden does not decode: %v", err)
	}
	if err := decoded.Validate(); err != nil {
		t.Fatalf("golden does not validate: %v", err)
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(decoded); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(buffer.String()) != strings.TrimSpace(string(want)) {
		t.Fatalf("document differs\n--- got ---\n%s\n--- want ---\n%s", buffer.String(), want)
	}
}

func TestValidationRefusesBrokenRelations(t *testing.T) {
	base := func() Data {
		data := Default()
		return data
	}
	data := base()
	data.Projects = []Project{{ID: "6ba7b810-9dad-11d1-80b4-00c04fd430c8", Name: "产品"}}
	if err := data.Validate(); err != nil {
		t.Fatalf("minimal document rejected: %v", err)
	}
	data.Projects = append(data.Projects, Project{
		ID: "9f2c4a1e-1111-4a2b-9c3d-5e6f7a8b9c0d", Name: "前端",
		Dependencies: []string{"6ba7b810-9dad-11d1-80b4-00c04fd430c8"},
	})
	if err := data.Validate(); err != nil {
		t.Fatalf("dependency chain rejected: %v", err)
	}
	cycle := base()
	cycle.Projects = []Project{
		{ID: "a", Name: "甲", Dependencies: []string{"b"}},
		{ID: "b", Name: "乙", Dependencies: []string{"a"}},
	}
	if err := cycle.Validate(); err == nil {
		t.Fatalf("cycle accepted: %v", err)
	}
	self := base()
	self.Projects = []Project{{ID: "a", Name: "甲", Dependencies: []string{"a"}}}
	if err := self.Validate(); err == nil {
		t.Fatalf("self dependency accepted: %v", err)
	}
	dangling := base()
	dangling.Tasks = []Task{{ID: "t1", Title: "任务"}}
	dangling.Runs = []Run{{ID: "r1", TaskID: "t1", Status: "queued"}}
	dangling.Tasks[0].CurrentRunID = strPtr("r2")
	if err := dangling.Validate(); err == nil {
		t.Fatal("dangling current run accepted")
	}
}

func TestValidationRefusesCredentialShapedTitles(t *testing.T) {
	data := Default()
	data.Projects = []Project{{ID: "p", Name: "sk-" + strings.Repeat("a", 30)}}
	if err := data.Validate(); err == nil {
		t.Fatal("credential-shaped name accepted")
	}
}

func TestStoreRefusesCorruptAndSymlink(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/tasks.v1.json"
	if err := os.WriteFile(path, []byte("{ not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (Store{Path: path}).Load(); err == nil || !strings.Contains(err.Error(), "损坏") {
		t.Fatalf("corrupt file accepted: %v", err)
	}
	missing := dir + "/missing.json"
	loaded, err := (Store{Path: missing}).Load()
	if err != nil || len(loaded.Tasks) != 0 || loaded.SchemaVersion != 1 {
		t.Fatalf("missing file: %+v %v", loaded, err)
	}
	unknown := dir + "/unknown.json"
	if err := os.WriteFile(unknown, []byte(`{"schema_version":1,"revision":0,"projects":[],"tasks":[],"runs":[],"attentions":[],"artifacts":[],"event_receipts":[],"future":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (Store{Path: unknown}).Load(); err == nil {
		t.Fatal("unknown field accepted")
	}
}

func strPtr(value string) *string { return &value }

func TestAttentionSummaryMatchesTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/attention.json")
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	var document struct {
		Data    Data             `json:"data"`
		Summary AttentionSummary `json:"summary"`
	}
	decoder := json.NewDecoder(bytes.NewReader(want))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&document); err != nil {
		t.Fatalf("golden does not decode: %v", err)
	}
	if err := document.Data.Validate(); err != nil {
		t.Fatalf("golden data does not validate: %v", err)
	}
	got := struct {
		Data    Data             `json:"data"`
		Summary AttentionSummary `json:"summary"`
	}{Data: document.Data, Summary: Summarize(document.Data)}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(got); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(buffer.String()) != strings.TrimSpace(string(want)) {
		t.Fatalf("summary differs\n--- got ---\n%s\n--- want ---\n%s", buffer.String(), want)
	}
}

func TestSummarizeCountsRunsOnceAndOrdersByPriority(t *testing.T) {
	data := Default()
	source := func(seed string) *Source {
		value := Source{AgentID: "claude", SessionID: strings.Repeat(seed, 64)}
		return &value
	}
	push := func(name, status, kind string, updated int64) {
		data.Tasks = append(data.Tasks, Task{
			ID: name + "-task", Title: name, Source: source(name[:1]),
			CurrentRunID: strPtr(name + "-run"), CreatedMS: updated, UpdatedMS: updated, Revision: 1,
		})
		data.Runs = append(data.Runs, Run{
			ID: name + "-run", TaskID: name + "-task", Status: status, StartedMS: updated, Revision: 1,
		})
		if kind != "" {
			data.Attentions = append(data.Attentions, Attention{
				ID: name + "-attention", RunID: name + "-run", Kind: kind, State: "open",
			})
		}
	}
	push("failed", "failed", "", 50)
	push("review", "ready", "result_review", 40)
	push("answer-old", "waiting", "answer", 10)
	push("answer-new", "waiting", "answer", 20)
	summary := Summarize(data)
	if summary.Total != 4 || summary.HumanCount != 3 || summary.FailedCount != 1 {
		t.Fatalf("counts: %+v", summary)
	}
	if summary.First == nil || summary.First.TaskID != "answer-new-task" {
		t.Fatalf("first: %+v", summary.First)
	}
	data.Tasks[3].ArchivedMS = int64Ptr(99)
	if next := Summarize(data); next.Total != 3 || next.First.TaskID != "answer-old-task" {
		t.Fatalf("archived still counted: %+v", next)
	}
}

func int64Ptr(value int64) *int64 { return &value }
