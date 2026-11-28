package engine

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"agentisland.local/core/remote"
	"agentisland.local/core/settings"
)

// The notification key names are an API contract: the interface reads the
// ledger diagnostics by exactly these names. If the engine state ever grows a
// camelCase rename, the interface silently shows 「未知」 while every other test
// stays green — the Go side reads struct fields, not the serialized names.
//
// The key list comes from testdata/notify-keys.json, which the browser
// regression (scripts/test-notify-latency-ui.mjs) reads too. Two copies of the
// literal list could be changed "consistently" into a new name while the
// interface keeps the old one; then both sides stay green and the real screen
// shows nothing.
func notifyContract(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile("testdata/notify-keys.json")
	if err != nil {
		t.Fatalf("读取通知契约夹具失败：%v", err)
	}
	var fixture map[string]any
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("契约夹具必须是合法 JSON：%v", err)
	}
	return fixture
}

func TestEngineStateNotifyKeysAreSnakeCaseContract(t *testing.T) {
	fixture := notifyContract(t)
	state := State{
		NotifyLatency: latency(), NotifyOutbound: latency(),
		NotifyPersistence: persistence(),
	}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("EngineState 必须可序列化：%v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("EngineState 必须是 JSON 对象：%v", err)
	}

	for _, key := range fixture["engine_state"].([]any) {
		name := key.(string)
		if _, ok := payload[name]; !ok {
			t.Fatalf("EngineState 必须以 %s 暴露；界面按这个键名读取，缺了即静默显示「未知」", name)
		}
	}
	for _, wrong := range []string{"notifyUnacked", "notifyEvicted", "notifyDuplicates", "notifyPersistence"} {
		if _, ok := payload[wrong]; ok {
			t.Fatalf("不得改名为 %s", wrong)
		}
	}

	persistence, ok := payload["notify_persistence"].(map[string]any)
	if !ok {
		t.Fatalf("持久化摘要必须在")
	}
	for _, key := range fixture["notify_persistence"].([]any) {
		name := key.(string)
		if _, ok := persistence[name]; !ok {
			t.Fatalf("持久化摘要缺 %s，界面会误判写盘状态", name)
		}
	}

	latency, ok := payload["notify_latency"].(map[string]any)
	if !ok {
		t.Fatalf("延迟摘要必须在")
	}
	for _, key := range fixture["notify_latency"].([]any) {
		name := key.(string)
		if _, ok := latency[name]; !ok {
			t.Fatalf("延迟摘要缺 %s，界面会读不到统计", name)
		}
	}
}

func TestNotificationEventKindsMatchTheContract(t *testing.T) {
	fixture := notifyContract(t)
	kinds := fixture["event_kinds"].([]any)
	switches := fixture["event_kind_switches"].(map[string]any)
	available := remote.AllEventKinds()
	if len(kinds) != len(available) {
		t.Fatalf("夹具的事件类型清单有 %d 项，remote.AllEventKinds 有 %d 项", len(kinds), len(available))
	}
	for index, item := range kinds {
		name := item.(string)
		if string(available[index]) != name {
			t.Fatalf("第 %d 项事件类型：代码是 %s，夹具写 %s", index, available[index], name)
		}
		key, ok := switches[name].(string)
		if !ok {
			t.Fatalf("夹具缺少 %s 的外发开关键", name)
		}
		field := "Send" + pascal(strings.TrimPrefix(key, "send_"))
		policy := settings.Policy{}
		value := reflect.ValueOf(&policy).Elem()
		target := value.FieldByName(field)
		if !target.IsValid() {
			t.Fatalf("通知策略没有 %s 开关", field)
		}
		target.SetBool(true)
		for _, other := range available {
			allowed := other.Allowed(policy)
			if other == remote.EventKind(name) && !allowed {
				t.Fatalf("%s 的外发开关 %s 打开后仍被拒绝", name, field)
			}
			if other != remote.EventKind(name) && allowed {
				t.Fatalf("只开 %s 时 %s 也被放行：事件类型与开关键错位", field, other)
			}
		}
	}
}

// pascal turns a snake_case switch key into the Go field name that carries it.
func pascal(value string) string {
	parts := strings.Split(value, "_")
	for index, part := range parts {
		if part == "" {
			continue
		}
		parts[index] = strings.ToUpper(part[:1]) + part[1:]
	}
	return strings.Join(parts, "")
}
