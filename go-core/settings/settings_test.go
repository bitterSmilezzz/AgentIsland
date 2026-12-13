package settings

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentisland.local/core/placement"
)

// Produced by the Rust store itself (settings.rs default_settings_json_is_the_wire_contract).
const goldenPath = "testdata/default-settings.json"

func golden(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	return strings.TrimSuffix(string(data), "\n")
}

func TestDefaultMatchesTheRustWireContract(t *testing.T) {
	want := golden(t)
	data, err := Default().Document()
	if err != nil {
		t.Fatal(err)
	}
	got := strings.TrimSuffix(string(data), "\n")
	if got != want {
		t.Fatalf("default settings JSON differs from Rust\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestRoundTripIsLossless(t *testing.T) {
	want := golden(t)
	parsed, err := decode([]byte(want))
	if err != nil {
		t.Fatal(err)
	}
	data, err := parsed.Normalized().Document()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSuffix(string(data), "\n"); got != want {
		t.Fatalf("round trip drifted\n%s", got)
	}
}

func TestPartialFileKeepsDefaultsForMissingFields(t *testing.T) {
	parsed, err := decode([]byte("{\"appearance\":\"dark\"}"))
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Appearance != "dark" || parsed.SidebarWidth != defaultSidebar || parsed.TokenAlertThreshold != 200_000 {
		t.Fatalf("missing fields did not keep defaults: %+v", parsed)
	}
}

func TestDirtyValuesAreClampedNotTrusted(t *testing.T) {
	dirty := []byte("{\"sidebar_width\":0,\"cpu_threshold\":1e999,\"sample_interval\":900,\"idle_sample_interval\":5,\"menu_bar_badge_mode\":\"bogus\",\"shell_mode\":\"SIDEBAR\",\"sidebar_edge\":\"top\",\"smtp_placeholder\":0}")
	parsed, err := decode(dirty)
	if err != nil {
		t.Fatal(err)
	}
	normalized := parsed.Normalized()
	if normalized.SidebarWidth != placement.MinSidebarWidth {
		t.Fatalf("sidebar width not clamped: %v", normalized.SidebarWidth)
	}
	// The Rust clamp table: 280..720 with NaN falling back to the default.
	for _, test := range []struct{ raw, want float64 }{
		{0, placement.MinSidebarWidth}, {300, 300}, {5000, placement.MaxSidebarWidth},
		{math.NaN(), placement.DefaultSidebarWidth}, {math.Inf(1), placement.MaxSidebarWidth},
		{placement.DefaultSidebarWidth, placement.DefaultSidebarWidth},
	} {
		settings := Default()
		settings.SidebarWidth = test.raw
		if got := settings.Normalized().SidebarWidth; got != test.want {
			t.Fatalf("normalized width %v = %v, want %v", test.raw, got, test.want)
		}
	}
	if normalized.CPUThreshold != Default().CPUThreshold {
		t.Fatalf("NaN did not fall back: %v", normalized.CPUThreshold)
	}
	if normalized.SampleInterval != 5 || normalized.IdleSampleInterval != 5 {
		t.Fatalf("dependent pair not levelled: %v/%v", normalized.SampleInterval, normalized.IdleSampleInterval)
	}
	if normalized.MenuBarBadgeMode != "iconOnly" || normalized.ShellMode != "sidebar" || normalized.SidebarEdge != "right" {
		t.Fatalf("enums not normalized: %+v", normalized)
	}
}

func TestSaveIsAtomicAndArchivesCorruptFile(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	broken := []byte("{ not json")
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), broken, 0o600); err != nil {
		t.Fatal(err)
	}
	if loaded := store.Load(); loaded.Appearance != "system" {
		t.Fatalf("corrupt file did not fall back: %+v", loaded)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	archived := 0
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "settings.json.broken-") {
			archived++
		}
	}
	if archived != 1 {
		t.Fatalf("expected exactly one archive, got %d", archived)
	}
	if err := store.Save(Default()); err != nil {
		t.Fatal(err)
	}
	if got := store.Load(); got.Appearance != "system" {
		t.Fatalf("saved settings did not reload: %+v", got)
	}
	leftovers, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range leftovers {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("staging file left behind: %s", entry.Name())
		}
	}
}

func TestPatchRefusesUnknownAndGuardedFields(t *testing.T) {
	base := Default()
	if _, err := base.Patch(map[string]json.RawMessage{"nope": json.RawMessage("1")}); err == nil {
		t.Fatal("unknown key accepted")
	}
	for _, guarded := range []string{"tool_token_budgets", "skipped_update_version"} {
		if _, err := base.Patch(map[string]json.RawMessage{guarded: json.RawMessage("{}")}); err == nil {
			t.Fatalf("%s accepted through the generic form", guarded)
		}
	}
	patched, err := base.Patch(map[string]json.RawMessage{"appearance": json.RawMessage("\"dark\"")})
	if err != nil {
		t.Fatal(err)
	}
	if patched.Appearance != "dark" || patched.SidebarWidth != base.SidebarWidth {
		t.Fatalf("patch did not merge: %+v", patched)
	}
}

func TestSaveWritesRustFloatForm(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	if err := store.Save(Default()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	want, _ := Default().Document()
	if string(data) != string(want) {
		t.Fatalf("stored bytes differ from Document()")
	}
}
