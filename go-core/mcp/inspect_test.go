package mcp

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMcpSnapshotMatchesTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/snapshot.json")
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	root := filepath.Join(os.TempDir(), "agentisland-mcp-fixture")
	_ = os.RemoveAll(root)
	defer os.RemoveAll(root)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, "config.toml")
	config := "[mcp_servers.alpha]\n" +
		"command = " + "\"alpha\"" + "\n" +
		"args = [" + "\"--flag\"" + "]\n" +
		"env_vars = [" + "\"ALPHA_TOKEN\"" + "]\n\n" +
		"[mcp_servers.beta]\n" +
		"url = " + "\"https://beta.invalid/mcp\"" + "\n" +
		"bearer_token_env_var = " + "\"BETA_TOKEN\"" + "\n\n" +
		"[mcp_servers.gamma]\n" +
		"command = " + "\"gamma\"" + "\n" +
		"experimental_environment = " + "\"remote\"" + "\n"
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := Inspect(configPath)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(struct {
		Snapshot Snapshot `json:"snapshot"`
	}{Snapshot: snapshot}); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(buffer.String()) != strings.TrimSpace(string(want)) {
		t.Fatalf("snapshot differs\n--- got ---\n%s\n--- want ---\n%s", buffer.String(), want)
	}
}

func TestInspectTreatsMissingConfigAsEmptyAndRejectsBrokenShapes(t *testing.T) {
	root := t.TempDir()
	missing := filepath.Join(root, "absent.toml")
	snapshot, err := Inspect(missing)
	if err != nil {
		t.Fatalf("missing config: %v", err)
	}
	if snapshot.Revision == "" || len(snapshot.Entries) != 0 || !snapshot.Writable {
		t.Fatalf("missing config snapshot: %+v", snapshot)
	}
	broken := filepath.Join(root, "broken.toml")
	if err := os.WriteFile(broken, []byte("mcp_servers = 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(broken); err == nil || !strings.Contains(err.Error(), "结构不受支持") {
		t.Fatalf("broken shape accepted: %v", err)
	}
	link := filepath.Join(root, "link.toml")
	if err := os.Symlink(broken, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := Inspect(link); err == nil || !strings.Contains(err.Error(), "普通文件") {
		t.Fatalf("symlink accepted: %v", err)
	}
}
