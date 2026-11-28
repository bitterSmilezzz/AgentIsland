package agents

import (
	"encoding/json"
	"os"
	"testing"
)

func TestResolveMatchesServerOwnedRegistry(t *testing.T) {
	profile := Profile{ID: "claude", Bundles: []string{"com.anthropic.claudefordesktop"}}
	target := Resolve(profile, nil)
	if target == nil || target.BundleID == nil || *target.BundleID != "com.anthropic.claudefordesktop" {
		t.Fatalf("bundle: %+v", target)
	}
	if target.ExactSession || target.URL != nil || target.Label != "打开工具" {
		t.Fatalf("inexact: %+v", target)
	}
	if target.Hint != "此工具暂不支持定位会话，只打开应用" {
		t.Fatalf("hint: %s", target.Hint)
	}
	cli := Profile{ID: "aider"}
	if Resolve(cli, nil) != nil {
		t.Fatal("CLI-only profile must have no desktop target")
	}
	if _, err := StoredTarget("aider", nil); err == nil {
		t.Fatal("CLI-only stored target must report why")
	}
}

func TestCodexTargetOnlyUsesCanonicalRolloutNames(t *testing.T) {
	profile, ok := Find("codex")
	if !ok {
		t.Fatal("codex profile missing")
	}
	path := "rollout-9f2c4a1e-1111-4a2b-9c3d-5e6f7a8b9c0d.jsonl"
	target := Resolve(profile, &path)
	if target == nil || !target.ExactSession || target.URL == nil {
		t.Fatalf("exact: %+v", target)
	}
	if *target.URL != "codex://threads/9f2c4a1e-1111-4a2b-9c3d-5e6f7a8b9c0d" {
		t.Fatalf("url: %s", *target.URL)
	}
	for _, bad := range []string{"notes.jsonl", "rollout-not-a-uuid.jsonl", "rollout-9f2c4a1e-1111-4a2b-9c3d.jsonl"} {
		if got := Resolve(profile, &bad); got == nil || got.ExactSession {
			t.Fatalf("non-canonical name became exact: %s", bad)
		}
	}
	target, err := StoredTarget("codex", nil)
	if err != nil || target == nil || target.ExactSession {
		t.Fatalf("codex without thread: %+v %v", target, err)
	}
}

func TestBuiltinCoversEveryRegistryProfile(t *testing.T) {
	ids := map[string]bool{}
	for _, profile := range Builtin() {
		if ids[profile.ID] {
			t.Fatalf("duplicate profile %s", profile.ID)
		}
		ids[profile.ID] = true
	}
	if len(ids) != 26 {
		t.Fatalf("expected 26 profiles, got %d", len(ids))
	}
}

func TestNavigationNamesMatchRustProfiles(t *testing.T) {
	data, err := os.ReadFile("testdata/profiles.json")
	if err != nil {
		t.Fatal(err)
	}
	var want []AgentProfile
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, profile := range want {
		names[profile.ID] = profile.Name
	}
	for _, profile := range Builtin() {
		if names[profile.ID] != profile.Name {
			t.Fatalf("%s label drift: %q", profile.ID, profile.Name)
		}
	}
}
