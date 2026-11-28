package layoutstore

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openRules(t *testing.T, valid func(string) bool) (RulesStore, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "window-layouts.v1.json")
	if valid == nil {
		return NewRulesStore(path), path
	}
	return NewRulesStoreForTools(path, valid), path
}

func TestSaveGetRoundtripAndRevisionConflictsDoNotWrite(t *testing.T) {
	store, path := openRules(t, nil)
	list, err := store.Save("工作布局", []string{"claude", "codex"}, TemplateSideBySide, 12, ScreenChoose, 0)
	if err != nil || list.Revision != 1 || len(list.Items) != 1 {
		t.Fatalf("save: %+v %v", list, err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save("第二次", []string{"claude", "codex"}, TemplateGrid, 12, ScreenPrimary, 0); err == nil || err.Error() != "布局规则已变化，请重新读取后保存" {
		t.Fatalf("stale save: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("stale save wrote the file: %v", err)
	}
	rule, err := store.Get(list.Items[0].ID, 1)
	if err != nil || rule.Name != "工作布局" || rule.Template != TemplateSideBySide || rule.ScreenPreference != ScreenChoose {
		t.Fatalf("get: %+v %v", rule, err)
	}
	if _, err := store.Get(list.Items[0].ID, 0); err == nil || err.Error() != "布局规则已变化，请重新读取" {
		t.Fatalf("stale get: %v", err)
	}
	if _, err := store.Get("missing", 1); err == nil || err.Error() != "布局规则已不存在" {
		t.Fatalf("missing get: %v", err)
	}
	if _, err := store.Save("工作布局", []string{"claude", "codex"}, TemplateGrid, 12, ScreenPrimary, 1); err == nil || err.Error() != "已有同名规则，请换一个名称" {
		t.Fatalf("duplicate name: %v", err)
	}
	next, err := store.Remove(list.Items[0].ID, 1)
	if err != nil || next.Revision != 2 {
		t.Fatalf("remove: %+v %v", next, err)
	}
}

func TestSaveValidationMatchesRustLimits(t *testing.T) {
	store, path := openRules(t, func(id string) bool { return id == "codex" || id == "claude" || id == "dim" })
	if _, err := store.Save("", []string{"codex"}, TemplateGrid, 0, ScreenPrimary, 0); err == nil || err.Error() != "规则名称应为 1–80 个字符且不能重复" {
		t.Fatalf("empty name: %v", err)
	}
	list, err := store.Save("空格 ", []string{"codex"}, TemplateGrid, 0, ScreenPrimary, 0)
	if err != nil || list.Items[0].Name != "空格" {
		t.Fatalf("padded name is trimmed like Rust: %+v %v", list, err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save("间距", []string{"codex"}, TemplateGrid, 65, ScreenPrimary, 1); err == nil || err.Error() != "窗口间距应在 0–64 点之间" {
		t.Fatalf("gap: %v", err)
	}
	if _, err := store.Save("并排", []string{"claude", "codex", "dim"}, TemplateSideBySide, 0, ScreenPrimary, 1); err == nil || err.Error() != "左右并排需要 2 个窗口" {
		t.Fatalf("side by side: %v", err)
	}
	if _, err := store.Save("主辅", []string{"codex", "claude"}, TemplateMainAndTwo, 0, ScreenPrimary, 1); err == nil || err.Error() != "主辅排列需要 3 个窗口" {
		t.Fatalf("main and two: %v", err)
	}
	if _, err := store.Save("无工具", nil, TemplateGrid, 0, ScreenPrimary, 1); err == nil || err.Error() != "规则工具不受支持，请重新选择窗口" {
		t.Fatalf("no tools: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("failed saves modified the rules file: %v", err)
	}
	if _, err := store.Save("合法", []string{"codex"}, TemplateGrid, 0, ScreenPrimary, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save("未知工具", []string{"other"}, TemplateGrid, 0, ScreenPrimary, 2); err == nil || err.Error() != "规则工具不受支持，请重新选择窗口" {
		t.Fatalf("unknown tool: %v", err)
	}
}

func TestSaveUsesTheInjectedToolValidator(t *testing.T) {
	store, _ := openRules(t, func(id string) bool { return id == "codex" })
	list, err := store.Save("代码", []string{"codex"}, TemplateGrid, 0, ScreenPrimary, 0)
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("known tool: %+v %v", list, err)
	}
	if _, err := store.Save("未知", []string{"claude"}, TemplateGrid, 0, ScreenPrimary, 1); err == nil || err.Error() != "规则工具不受支持，请重新选择窗口" {
		t.Fatalf("unknown tool: %v", err)
	}
}

func TestSaveNeverTrustsAPartialName(t *testing.T) {
	store, _ := openRules(t, nil)
	if _, err := store.Save(strings.Repeat("名", 81), []string{"codex"}, TemplateGrid, 0, ScreenPrimary, 0); err == nil || err.Error() != "规则名称应为 1–80 个字符且不能重复" {
		t.Fatalf("long name: %v", err)
	}
}
