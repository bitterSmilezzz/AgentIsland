package tasks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCredentialShapedBodyIsNeverWritten pins one sentence the interface states
// plainly: "可识别的凭据内容不会保存". Two write paths accept a body — a progress
// record and a new artifact version — and both refuse a credential-shaped body
// before writing it. Nothing asserted that. Removing either check would have left
// every test green while a pasted API key quietly landed on disk in tasks.v1.json
// and its blob.
//
// The assertion is on the file, not only on the error: a refusal that still wrote
// the body would satisfy "an error was returned" and still leak the value.
func TestCredentialShapedBodyIsNeverWritten(t *testing.T) {
	for _, mode := range []string{"progress", "new version"} {
		t.Run(mode, func(t *testing.T) {
			store := WriteStore{Path: filepath.Join(t.TempDir(), "tasks.v1.json")}
			data, err := store.Create("任务", nil, 0, 1)
			if err != nil {
				t.Fatal(err)
			}
			taskID, title := data.Tasks[0].ID, "产出"
			record := func(text string) (Data, error) {
				return store.RecordProgress(taskID, "ready", nil, &title, &text, data.Revision, 2)
			}
			if mode == "new version" {
				// The artifact has to exist first, which is the state a version
				// write happens in.
				data, err = record("初稿")
				if err != nil {
					t.Fatal(err)
				}
				artifactID := data.Artifacts[0].ID
				record = func(text string) (Data, error) {
					return store.RecordArtifactVersion(taskID, artifactID, title, text, data.Revision, 3)
				}
			}

			// Every shape prompts.KnownPrivate recognises, and nothing else. The list
			// is asserted as a set: a first version of this test had to drop "AIza"
			// because the product did not know it, which meant the gateway redactor
			// masked a Google key in transit while this write path stored it
			// verbatim. The gap was in the product, not in the test.
			for _, secret := range []string{
				"sk-" + strings.Repeat("a", 32),
				"ghp_" + strings.Repeat("b", 30),
				"AKIA" + strings.Repeat("C", 16),
				"xoxb-" + strings.Repeat("d", 20),
			} {
				body := "说明\n" + secret + "\n结尾"
				if _, err := record(body); err == nil {
					t.Fatalf("%s: a credential-shaped body must be refused", secret[:6])
				}
				// The refusal must not have written it: read the whole file back and
				// look for the value itself, not for a message about it.
				on, err := os.ReadFile(store.Path)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(on), secret) {
					t.Fatalf("%s was written to the task file despite the refusal", secret[:6])
				}
			}

			// Google and GitLab keys are the shapes the gateway redactor already
			// recognised while this build's own "recognised" list did not. A key
			// that redact masks in transit must not be written verbatim into
			// tasks.v1.json, or the same text is private on one path and a plain
			// literal on another.
			for _, secret := range []string{
				"AIza" + strings.Repeat("D", 30),
				"glpat-" + strings.Repeat("e", 24),
			} {
				body := "说明\n" + secret + "\n结尾"
				if _, err := record(body); err == nil {
					t.Fatalf("%s: a credential-shaped body must be refused", secret[:6])
				}
				on, err := os.ReadFile(store.Path)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(on), secret) {
					t.Fatalf("%s was written to the task file despite the refusal", secret[:6])
				}
			}
			// The negative control: an ordinary body still writes. Without it the
			// loop above would pass if every body were refused.
			if _, err := record("正常的产出正文，没有凭据。"); err != nil {
				t.Fatalf("an ordinary body must still be accepted: %v", err)
			}
		})
	}
}
