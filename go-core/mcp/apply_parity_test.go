package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"agentisland.local/core/capabilities"
	"agentisland.local/core/provider"
)

func TestMcpApplyMatchesRustAcrossTOMLLayouts(t *testing.T) {
	data, err := os.ReadFile("testdata/apply.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		Shape  string
		Source string
		Steps  []struct {
			Operation wireOperation
			Preview   wirePreview
			Result    Applied
			Updated   string
		}
	}
	if err := json.Unmarshal(data, &fixtures); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range fixtures {
		t.Run(fixture.Shape, func(t *testing.T) {
			config, backups := applyFixture(t)
			original := fixture.Source
			if err := os.WriteFile(config, []byte(original), 0o600); err != nil {
				t.Fatal(err)
			}
			for i, step := range fixture.Steps {
				operation := step.Operation.operation()
				plan, err := PreviewOperation(config, operation, provider.ConfigRevision(original))
				if err != nil {
					t.Fatalf("step %d preview: %v", i, err)
				}
				applied, err := Apply(config, backups, operation, plan.Revision, plan.PlanID, int64(i+1))
				if err != nil {
					t.Fatalf("step %d apply: %v", i, err)
				}
				if got := readApplyFixture(t, filepath.Join(backups, applied.BackupName)); got != original {
					t.Fatalf("step %d backup differs from input", i)
				}
				// Later plans hash local bytes because the two writers preserve
				// different whitespace around changed assignments. The first step
				// still compares the complete Rust wire contract.
				if i > 0 {
					step.Preview.Revision, step.Preview.PlanID = plan.Revision, plan.PlanID
				}
				wantPreview := step.Preview.toPreview()
				if !reflect.DeepEqual(plan, wantPreview) {
					t.Fatalf("step %d preview differs: got %+v, want %+v", i, plan, wantPreview)
				}
				updated := readApplyFixture(t, config)
				if applied.Revision != provider.ConfigRevision(updated) {
					t.Fatalf("step %d receipt does not hash stored bytes", i)
				}
				if got, want := parsedConfig(t, updated), parsedConfig(t, step.Updated); got != want {
					t.Fatalf("step %d configuration differs from Rust\ngot:\n%s\nwant:\n%s", i, updated, step.Updated)
				}
				if updated != step.Updated {
					step.Result.Revision = applied.Revision
				}
				if applied != step.Result {
					t.Fatalf("step %d receipt differs: got %+v, want %+v", i, applied, step.Result)
				}
				original = updated
			}
		})
	}
}

func TestMcpApplyOnlyTouchesAddressedTOML(t *testing.T) {
	config, backups := applyFixture(t)
	before := "note = \"\"\"\n[mcp_servers.decoy]\n# part of a string\n\"\"\"\r\n\r\n"
	target := "[ mcp_servers . 'docs' ] # target\r\nurl = 'https://example.invalid/old'\r\n" +
		"enabled  =  true   # switch\r\nstartup_timeout_sec = 20 # custom\r\n"
	after := "\r\n[mcp_servers.docs.policy]\r\nmode = 'local'\r\n\r\n" +
		"# sibling\r\n[mcp_servers.decoy]\r\ncommand = 'fixture'\r\n"
	original := before + target + after
	if err := os.WriteFile(config, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	op := Operation{Kind: "set_enabled", Name: "docs", Enabled: false}
	plan, err := PreviewOperation(config, op, provider.ConfigRevision(original))
	if err != nil {
		t.Fatal(err)
	}
	if !plan.PreservesAdvanced {
		t.Fatal("preview omitted advanced fields")
	}
	if _, err := Apply(config, backups, op, plan.Revision, plan.PlanID, 1); err != nil {
		t.Fatal(err)
	}
	want := before + strings.Replace(target, "  true   # switch", "  false   # switch", 1) + after
	if got := readApplyFixture(t, config); got != want {
		t.Fatalf("toggle changed other bytes: %q", got)
	}
}

func TestMcpPreviewRejectsOversizeOutputAndDuplicateTable(t *testing.T) {
	config, backups := applyFixture(t)
	op := Operation{Kind: "save", Config: &Draft{Name: "demo", Enabled: true, Transport: Transport{Kind: "http", URL: "https://example.invalid/mcp"}}}
	fixtures := []struct{ name, text, message string }{
		{"size", "#" + strings.Repeat("x", MaxConfigBytes-2) + "\n", "超过限额"},
		{"duplicate", "[mcp_servers.demo]\nurl='https://example.invalid/old'\n[mcp_servers.demo]\nenabled = true\n", "格式不可读"},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			if err := os.WriteFile(config, []byte(fixture.text), 0o600); err != nil {
				t.Fatal(err)
			}
			revision := provider.ConfigRevision(fixture.text)
			if _, err := PreviewOperation(config, op, revision); err == nil || !strings.Contains(err.Error(), fixture.message) {
				t.Fatalf("preview: %v", err)
			}
			if _, err := Apply(config, backups, op, revision, "wrong", 1); err == nil || !strings.Contains(err.Error(), fixture.message) {
				t.Fatalf("apply: %v", err)
			}
			if _, err := os.Stat(backups); !os.IsNotExist(err) {
				t.Fatalf("refused operation created backups: %v", err)
			}
			if got := readApplyFixture(t, config); got != fixture.text {
				t.Fatal("refused operation changed configuration")
			}
		})
	}
}

func parsedConfig(t *testing.T, text string) string {
	t.Helper()
	document, err := capabilities.ParseTOML(text)
	if err != nil {
		t.Fatal(err)
	}
	return document.CanonicalString()
}

func readApplyFixture(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
