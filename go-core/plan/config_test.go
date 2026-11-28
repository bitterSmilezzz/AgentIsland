package plan

import (
	"strings"
	"testing"
)

func TestCredentialKeysAndEnvReferences(t *testing.T) {
	for _, key := range []string{"api_key", "accessToken", "PASSWORD", "client_secret", "authorization", "private_key", "credential"} {
		if !CredentialKey(key) {
			t.Fatalf("credential key not detected: %s", key)
		}
	}
	for _, key := range []string{"model", "timeout", "command", "matcher"} {
		if CredentialKey(key) {
			t.Fatalf("ordinary key treated as credential: %s", key)
		}
	}
	for _, value := range []string{"env:OPENAI_API_KEY", "$\u007bTOKEN\u007d"} {
		if !envReference(value) {
			t.Fatalf("reference not accepted: %s", value)
		}
	}
	for _, value := range []string{"literal", "env:", "$\u007b\u007d", "env:1BAD", "env:BAD-NAME"} {
		if envReference(value) {
			t.Fatalf("invalid reference accepted: %s", value)
		}
	}
}

func TestSafeConfigRejectsLiteralSecrets(t *testing.T) {
	private := map[string]any{"api_key": "sk-live-0123456789abcdef"} // nosec: synthetic credential-shape fixture
	if SafeConfig(private, false) {
		t.Fatalf("literal credential accepted")
	}
	referenced := map[string]any{"api_key": "env:OPENAI_API_KEY"} // nosec: synthetic credential-shape fixture
	if !SafeConfig(referenced, false) {
		t.Fatalf("environment reference rejected")
	}
	literalEnv := map[string]any{"env": map[string]any{"TOKEN": "abcdef"}}
	if SafeConfig(literalEnv, false) {
		t.Fatalf("literal env value accepted")
	}
	referenceEnv := map[string]any{"env": map[string]any{"TOKEN": "env:TOKEN"}}
	if !SafeConfig(referenceEnv, false) {
		t.Fatalf("env reference rejected")
	}
	if SafeConfig(map[string]any{"note": "password=fixture-only"}, false) {
		t.Fatalf("private string accepted")
	}
}

func TestDecodeSettingsRejectsDuplicateKeys(t *testing.T) {
	if _, err := DecodeSettings([]byte(`{"model":"a","model":"b"}`)); err == nil {
		t.Fatalf("duplicate key accepted")
	}
	if _, err := DecodeSettings([]byte(`[]`)); err == nil {
		t.Fatalf("array settings accepted")
	}
	if _, err := DecodeSettings(make([]byte, ConfigCap+1)); err == nil {
		t.Fatalf("oversized settings accepted")
	}
	if _, err := DecodeSettings([]byte(`{"model":"claude-sonnet-4","hooks":{}}`)); err != nil {
		t.Fatalf("plain settings rejected: %v", err)
	}
}

func TestEditHooksOwnsOnlyItsExactGroup(t *testing.T) {
	value := map[string]any{"model": "claude-sonnet-4"}
	const command = "'/Applications/AgentIsland.app/Contents/MacOS/agentisland' --claude-plan-hook"
	edited, err := EditHooks(value, true, command)
	if err != nil {
		t.Fatal(err)
	}
	installed, err := HookInstalled(edited, &Owner{SchemaVersion: 1, Command: command}, command)
	if err != nil || !installed {
		t.Fatalf("install: %v %v", installed, err)
	}
	groups := edited["hooks"].(map[string]any)["PreToolUse"].([]any)
	groups = append(groups, map[string]any{"matcher": "ExitPlanMode", "hooks": []any{map[string]any{"type": "command", "command": "other --claude-plan-hook", "timeout": float64(5), "note": "keep"}}})
	edited["hooks"].(map[string]any)["PreToolUse"] = groups
	if _, err := HookInstalled(edited, &Owner{SchemaVersion: 1, Command: command}, command); err == nil {
		t.Fatalf("foreign reserved hook not detected")
	}
	removed, err := EditHooks(edited, false, command)
	if err != nil {
		t.Fatal(err)
	}
	remaining := removed["hooks"].(map[string]any)["PreToolUse"].([]any)
	if len(remaining) != 1 {
		t.Fatalf("unrelated group was removed: %+v", remaining)
	}
	group := remaining[0].(map[string]any)
	item := group["hooks"].([]any)[0].(map[string]any)
	if item["note"] != "keep" {
		t.Fatalf("unknown metadata lost: %+v", item)
	}
	if strings.Contains(item["command"].(string), command) {
		t.Fatalf("owned hook not removed")
	}
}

func TestHookInstalledRequiresExactOwnerCommand(t *testing.T) {
	const command = "'/bin/agentisland' --claude-plan-hook"
	value := map[string]any{"hooks": map[string]any{"PreToolUse": []any{
		map[string]any{"matcher": "ExitPlanMode", "hooks": []any{HookEntry(command)}},
	}}}
	if _, err := HookInstalled(value, nil, command); err == nil {
		t.Fatalf("reserved hook without owner was not an ownership conflict")
	}
	if installed, err := HookInstalled(value, &Owner{SchemaVersion: 1, Command: command}, command); err != nil || !installed {
		t.Fatalf("exact owner refused: %v %v", installed, err)
	}
	other := map[string]any{"hooks": map[string]any{"PreToolUse": []any{
		map[string]any{"matcher": "ExitPlanMode", "hooks": []any{HookEntry("'/bin/other' --claude-plan-hook")}},
	}}}
	if _, err := HookInstalled(other, &Owner{SchemaVersion: 1, Command: command}, command); err == nil {
		t.Fatalf("different command claimed as owned")
	}
}
