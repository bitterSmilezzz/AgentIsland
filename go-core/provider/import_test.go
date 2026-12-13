package provider

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImportPreviewMatchesTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/import.json")
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	dir := t.TempDir()
	seed := `[{"id":"existing","name":"Existing","model":"m0","provider_id":"p0","provider_name":"P0","base_url":"http://127.0.0.1:1/v1","env_key":"K","wire_api":"responses"}]`
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	bundle := `{"schema_version":1,"profiles":[{"id":"existing","name":"Existing","model":"m0","provider_id":"p0","provider_name":"P0","base_url":"http://127.0.0.1:1/v1","env_key":"K","wire_api":"responses"},{"id":"fresh","name":"Fresh","model":"gpt-4o","provider_id":"fresh","provider_name":"Fresh","base_url":"https://fresh.invalid/v1","env_key":"FRESH_KEY","wire_api":"responses"}]}`
	preview, err := PreviewImport(dir, bundle)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(struct {
		Preview ImportPreview `json:"preview"`
	}{Preview: preview}); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(buffer.String()) != strings.TrimSpace(string(want)) {
		t.Fatalf("preview differs\n--- got ---\n%s\n--- want ---\n%s", buffer.String(), want)
	}
}

func TestImportBundleAppliesOnlyWithMatchingRevision(t *testing.T) {
	dir := t.TempDir()
	seed := `[{"id":"existing","name":"Existing","model":"m0","provider_id":"p0","provider_name":"P0","base_url":"http://127.0.0.1:1/v1","env_key":"K","wire_api":"responses"}]`
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	bundle := `{"schema_version":1,"profiles":[{"id":"fresh","name":"Fresh","model":"gpt-4o","provider_id":"fresh","provider_name":"Fresh","base_url":"https://fresh.invalid/v1","env_key":"FRESH_KEY","wire_api":"responses"}]}`
	preview, err := PreviewImport(dir, bundle)
	if err != nil {
		t.Fatal(err)
	}
	if count, err := ImportBundle(dir, bundle, "wrong"); err == nil || count != 0 {
		t.Fatalf("stale revision accepted: %d %v", count, err)
	}
	count, err := ImportBundle(dir, bundle, preview.Revision)
	if err != nil || count != 1 {
		t.Fatalf("import: %d %v", count, err)
	}
	after, err := ListChecked(filepath.Join(dir, "profiles.json"))
	if err != nil || len(after) != 2 {
		t.Fatalf("list after import: %d %v", len(after), err)
	}
}

func TestPreviewImportRejectsBadBundles(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		text string
		want string
	}{
		{"oversized", strings.Repeat(" ", 65537), "64 KB"},
		{"not json", "nope", "白名单"},
		{"unknown field", `{"schema_version":1,"profiles":[],"extra":true}`, "白名单"},
		{"bad version", `{"schema_version":2,"profiles":[]}`, "版本"},
		{"too many", `{"schema_version":1,"profiles":[` + strings.Repeat(`{"id":"p","name":"N","model":"m","provider_id":"p","provider_name":"P","base_url":"http://127.0.0.1:1/v1","env_key":"K","wire_api":"responses"},`, 101) + `{"id":"p","name":"N","model":"m","provider_id":"p","provider_name":"P","base_url":"http://127.0.0.1:1/v1","env_key":"K","wire_api":"responses"}]}`, "数量"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := PreviewImport(dir, tc.text)
			if err == nil {
				t.Fatalf("expected rejection")
			}
			if tc.want != "" && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}
