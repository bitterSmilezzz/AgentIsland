package mcp

import (
	"agentisland.local/core/provider"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMcpPreviewMatchesTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/preview.json")
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	root := t.TempDir()
	configPath := filepath.Join(root, "config.toml")
	config := "[mcp_servers.alpha]\n" +
		"command = " + "\"alpha\"" + "\n" +
		"args = []\n" +
		"env_vars = []\n" +
		"enabled = true\n\n" +
		"[features]\n" +
		"fixture = true\n"
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	revision := providerConfigRevision(config)
	toggle := Operation{Kind: "set_enabled", Name: "alpha", Enabled: false}
	enabled, err := PreviewOperation(configPath, toggle, revision)
	if err != nil {
		t.Fatalf("toggle preview: %v", err)
	}
	bearer := (*string)(nil)
	addition := Operation{
		Kind:    "save",
		Replace: false,
		Config: &Draft{
			Name:    "beta",
			Enabled: true,
			Transport: Transport{
				Kind: "http", URL: "https://beta.invalid/mcp", BearerTokenEnvVar: bearer,
			},
		},
	}
	added, err := PreviewOperation(configPath, addition, revision)
	if err != nil {
		t.Fatalf("add preview: %v", err)
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(struct {
		Enabled Preview `json:"enabled"`
		Added   Preview `json:"added"`
	}{Enabled: enabled, Added: added}); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(buffer.String()) != strings.TrimSpace(string(want)) {
		t.Fatalf("preview differs\n--- got ---\n%s\n--- want ---\n%s", buffer.String(), want)
	}
}

func TestPreviewOperationRefusesStaleAndBrokenRequests(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.toml")
	config := "[mcp_servers.alpha]\ncommand = \"alpha\"\nargs = []\nenv_vars = []\n"
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	revision := providerConfigRevision(config)
	if _, err := PreviewOperation(configPath, Operation{Kind: "set_enabled", Name: "alpha"}, "stale"); err == nil || !strings.Contains(err.Error(), "已变化") {
		t.Fatalf("stale revision accepted: %v", err)
	}
	if _, err := PreviewOperation(configPath, Operation{Kind: "set_enabled", Name: "missing"}, revision); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("missing entry accepted: %v", err)
	}
	if _, err := PreviewOperation(configPath, Operation{Kind: "save", Replace: false, Config: &Draft{Name: "alpha", Enabled: true, Transport: Transport{Kind: "stdio", Command: "x"}}}, revision); err == nil || !strings.Contains(err.Error(), "已变化") {
		t.Fatalf("replace mismatch accepted: %v", err)
	}
	if _, err := PreviewOperation(configPath, Operation{Kind: "unknown"}, revision); err == nil {
		t.Fatalf("unknown operation accepted: %v", err)
	}
}

func TestPreviewOperationReportsAdvancedFields(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.toml")
	config := "[mcp_servers.alpha]\n" +
		"command = " + "\"alpha\"" + "\n" +
		"args = []\n" +
		"env_vars = []\n" +
		"experimental_environment = " + "\"local\"" + "\n"
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	revision := providerConfigRevision(config)
	preview, err := PreviewOperation(configPath, Operation{Kind: "set_enabled", Name: "alpha", Enabled: false}, revision)
	if err != nil {
		t.Fatal(err)
	}
	if !preview.PreservesAdvanced {
		t.Fatalf("advanced key not reported: %+v", preview)
	}
}

func providerConfigRevision(text string) string {
	return provider.ConfigRevision(text)
}
