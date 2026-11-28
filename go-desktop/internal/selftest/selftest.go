package selftest

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"agentisland.local/core/agents"
	"agentisland.local/core/cleaner"
	"agentisland.local/core/duration"
	"agentisland.local/core/installed"
	"agentisland.local/core/sessionprobe"
	"agentisland.local/core/todos"
	"agentisland.local/desktop/internal/engine"
)

type Check struct {
	Name   string  `json:"name"`
	Passed bool    `json:"passed"`
	Detail *string `json:"detail"`
}

type Report struct {
	Passed int     `json:"passed"`
	Failed int     `json:"failed"`
	Checks []Check `json:"checks"`
}

// Text is the human-readable selftest output shared by CLI and logs.
func (r Report) Text() string {
	var out strings.Builder
	out.WriteString("AgentIsland selftest — 核心逻辑断言\n")
	for _, check := range r.Checks {
		if check.Passed {
			out.WriteString("  ✅ " + check.Name + "\n")
		} else {
			detail := ""
			if check.Detail != nil {
				detail = "（实际：" + *check.Detail + "）"
			}
			out.WriteString("  ❌ " + check.Name + detail + "\n")
		}
	}
	if r.Failed == 0 {
		out.WriteString("✅ 全部通过\n")
	} else {
		out.WriteString("❌ 有检查未通过\n")
	}
	return out.String()
}

type runner struct{ checks []Check }

func (r *runner) check(name string, condition bool, detail string) {
	check := Check{Name: name, Passed: condition}
	if !condition && detail != "" {
		check.Detail = &detail
	}
	r.checks = append(r.checks, check)
}

func (r *runner) finish() Report {
	passed := 0
	for _, check := range r.checks {
		if check.Passed {
			passed++
		}
	}
	return Report{Passed: passed, Failed: len(r.checks) - passed, Checks: r.checks}
}

// Run executes the synthetic core checks this build can perform today.
func Run() Report {
	r := &runner{}
	now := time.Now()
	value := func(v float64) *float64 { return &v }
	none := (*float64)(nil)
	r.check("无进程时判为 offline", engine.DecideLevel(false, none, none, 600, 6) == "offline", "offline")
	r.check("进程在且 5 秒内有写入 ⇒ working", engine.DecideLevel(true, value(0), value(5), 600, 6) == "working", "working")
	r.check("进程在、超窗口无写入、CPU 0 ⇒ idle", engine.DecideLevel(true, value(0), value(300000), 600, 6) == "idle", "idle")
	r.check("CPU 高而无写入 ⇒ working（靠 CPU 那一路）", engine.DecideLevel(true, value(25), value(300000), 600, 6) == "working", "working")
	for seconds, want := range map[float64]string{2: "刚刚", 30: "30s 前", 120: "2m 前", 7200: "2h 前"} {
		secondsValue := seconds
		r.check(fmt.Sprintf("活动文案 %.0fs ⇒ %s", seconds, want), engine.TimeAgoText(&secondsValue) == want, engine.TimeAgoText(&secondsValue))
	}
	r.check("没有活动信号 ⇒ —（不是「刚刚」）", engine.TimeAgoText(nil) == "—", engine.TimeAgoText(nil))
	profiles := agents.BuiltinProfiles()
	ids := make([]string, 0, len(profiles))
	for _, profile := range profiles {
		ids = append(ids, profile.ID)
	}
	sorted := append([]string(nil), ids...)
	sort.Strings(sorted)
	unique := 0
	for index, id := range sorted {
		if index == 0 || id != sorted[index-1] {
			unique++
		}
	}
	r.check("内置档案 id 唯一", unique == len(ids), fmt.Sprintf("%d 个 id、%d 个唯一", len(ids), unique))
	hasDim := false
	for _, id := range ids {
		if id == "dim" {
			hasDim = true
		}
	}
	r.check("注册表含 dim", hasDim, "注册表里找不到 dim")
	r.check("内置档案数量 ≥ 12", len(profiles) >= 12, fmt.Sprintf("%d", len(profiles)))
	var cursor, dim *agents.AgentProfile
	for index := range profiles {
		if profiles[index].ID == "cursor" {
			candidate := profiles[index]
			cursor = &candidate
		}
		if profiles[index].ID == "dim" {
			candidate := profiles[index]
			dim = &candidate
		}
	}
	if cursor != nil && dim != nil {
		service := "/System/Library/PrivateFrameworks/TextInputUIMacHelper.framework/Versions/A/XPCServices/CursorUIViewService.xpc/Contents/MacOS/CursorUIViewService"
		r.check("CursorUIViewService 不该被当成 Cursor", !cleaner.ProfileMatches(*cursor, "CursorUIViewService", service), "误报了")
		r.check("用户路径的 DimAgent 应命中 dim", cleaner.ProfileMatches(*dim, "DimAgent", "/Applications/DimAgent.app/Contents/MacOS/DimAgent"), "没命中")
		r.check("ssh-agent 不该被任何档案命中", !cleaner.ProfileMatches(*dim, "ssh-agent", "/usr/sbin/ssh-agent"), "误报了")
	} else {
		r.check("cursor / dim 档案存在", false, "注册表缺档案")
	}
	hinted := agents.AgentProfile{ProcessNames: []string{"nothing-matches-this"}, CmdlineHints: []string{"dimcode/cli.js"}}
	r.check("命令行提示词也能命中（npm 装的 CLI 跑在 node 里）", cleaner.ProfileMatchesArgv(hinted, "node", "/usr/local/bin/node", []string{"node", "/usr/local/lib/node_modules/dimcode/cli.js"}), "没命中")
	excluded := agents.AgentProfile{ProcessNames: []string{"DimAgent"}, PathExcludes: []string{"/System/"}}
	r.check("路径排除表命中时即使名字对上也要否决", !cleaner.ProfileMatchesArgv(excluded, "DimAgent", "/System/Library/CoreServices/DimAgent", nil), "误报了")
	directory, err := os.MkdirTemp("", "agentisland-selftest-")
	if err == nil {
		file := filepath.Join(directory, "session.jsonl")
		_ = os.WriteFile(file, []byte("{}\n"), 0o600)
		info, statErr := os.Stat(file)
		r.check("写入后能读到最新活动时间", statErr == nil && info.ModTime().UnixMilli() > 0, "读不到")
		_ = os.RemoveAll(directory)
	} else {
		r.check("写入后能读到最新活动时间", false, err.Error())
	}
	hungWindow := 5 * time.Minute
	if value := engine.IsHung(nil, nil, now, hungWindow); value != nil {
		r.check("从未观测到运行 ⇒ 卡死判为「判不出」而不是「没有卡死」", false, fmt.Sprintf("%v", value))
	} else {
		r.check("从未观测到运行 ⇒ 卡死判为「判不出」而不是「没有卡死」", true, "")
	}
	short := now.Add(-time.Minute)
	if value := engine.IsHung(&short, nil, now, hungWindow); value != nil {
		r.check("观测窗口不足阈值 ⇒ 仍然是「判不出」", false, fmt.Sprintf("%v", value))
	} else {
		r.check("观测窗口不足阈值 ⇒ 仍然是「判不出」", true, "")
	}
	long := now.Add(-10 * time.Minute)
	if value := engine.IsHung(&long, &long, now, hungWindow); value == nil || !*value {
		r.check("连续 10 分钟高 CPU ⇒ 明确判成卡死", false, fmt.Sprintf("%v", value))
	} else {
		r.check("连续 10 分钟高 CPU ⇒ 明确判成卡死", true, "")
	}
	todoDir, err := os.MkdirTemp("", "agentisland-selftest-todos-")
	if err == nil {
		store := todos.New(todoDir)
		_, firstErr := store.Add("自检加一条", 1_000)
		_, secondErr := store.Add("再加一条", 2_000)
		added := firstErr == nil && secondErr == nil
		pending := store.Snapshot(0).Pending
		_, toggleErr := store.Toggle("1")
		_, removeErr := store.Remove("2")
		_, clearErr := store.ClearDone()
		cleaned := clearErr == nil && len(store.Snapshot(0).Items) == 0
		r.check("待办：加两条 ⇒ 未完成 2；勾一条 ⇒ 1；删一条 ⇒ 剩 1；清已完成 ⇒ 空", added && pending == 2 && toggleErr == nil && removeErr == nil && cleaned, fmt.Sprintf("added=%v pending=%d toggle=%v remove=%v clear=%v", added, pending, toggleErr, removeErr, cleaned))
		_ = os.RemoveAll(todoDir)
	}
	tracker := duration.NewTracker()
	nowMillis := now.UnixMilli()
	tracker.Record("selftest", 10, nowMillis-1_000)
	tracker.Record("selftest", 20, nowMillis-2_000)
	tracker.Record("selftest", 999, nowMillis-duration.DefaultWindowMS-1)
	stats := tracker.Stats("selftest", duration.DefaultWindowMS, nowMillis)
	r.check("任务效能：两次记录 ⇒ 合计 30 秒、平均 15 秒、最长 20 秒（窗口外不算）", stats.TaskCount == 2 && math.Abs(stats.TotalWorkTime-30) < 1e-9 && math.Abs(stats.AverageDuration-15) < 1e-9 && math.Abs(stats.MaxDuration-20) < 1e-9, fmt.Sprintf("%+v", stats))
	empty := tracker.Stats("nobody", duration.DefaultWindowMS, nowMillis)
	r.check("没有任务样本时平均时长写 —（不是 0秒/次）", empty.FormattedAverage == "—" && empty.FormattedTotalTime == "0秒", fmt.Sprintf("%+v", empty))
	encode := func(value any) string {
		data, _ := json.Marshal(value)
		return string(data)
	}
	claudeQuestion := encode(map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"content": []any{map[string]any{
				"type": "tool_use", "id": "toolu_1", "name": "AskUserQuestion",
				"input": map[string]any{"questions": []any{map[string]any{"question": "要继续吗？"}}},
			}},
		},
	})
	claudeProbe := sessionprobe.ProbeClaude([]string{claudeQuestion}, "selftest/claude.jsonl")
	r.check("Claude：待回答的 AskUserQuestion ⇒ 待确认", claudeProbe.Signal != nil && claudeProbe.Signal.Kind == sessionprobe.SignalAttention && claudeProbe.Signal.Message == "要继续吗？", fmt.Sprintf("%+v", claudeProbe))
	claudeTool := encode(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": "toolu_2", "name": "Bash", "input": map[string]any{"command": "ls"}}}}})
	claudeResult := encode(map[string]any{"type": "user", "message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "toolu_2"}}}})
	resolved := sessionprobe.ProbeClaude([]string{claudeTool, claudeResult}, "selftest/claude.jsonl")
	r.check("Claude：工具结果收口后不再判为在途", resolved.Signal == nil, fmt.Sprintf("%+v", resolved.Signal))
	codexComplete := encode(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "task_complete", "turn_id": "turn_1"}})
	codexProbe := sessionprobe.ProbeCodex([]string{codexComplete}, "selftest/codex.jsonl")
	r.check("Codex：task_complete ⇒ 完成", codexProbe.Signal != nil && codexProbe.Signal.Kind == sessionprobe.SignalCompleted, fmt.Sprintf("%+v", codexProbe))
	clineProbe := sessionprobe.ProbeCline([]string{encode([]any{map[string]any{"ask": "followup", "text": "要继续吗？"}})}, "selftest/ui_messages.json")
	r.check("Cline：followup ⇒ 待确认", clineProbe.Signal != nil && clineProbe.Signal.Kind == sessionprobe.SignalAttention, fmt.Sprintf("%+v", clineProbe))
	zcodeStale := encode(map[string]any{"completedAt": "2026-11-24T01:00:00Z", "requestId": "req-1", "response": map[string]any{"toolCalls": []any{map[string]any{"name": "Read", "input": map[string]any{"file_path": "a.go"}}}}})
	zcodeProbe := sessionprobe.ProbeZCode([]string{zcodeStale}, "selftest/zcode.jsonl", 1795484400000)
	r.check("ZCode：超过三分钟的旧请求不判为活动", zcodeProbe.Signal == nil, fmt.Sprintf("%+v", zcodeProbe.Signal))
	artifactDoc := map[string]any{
		"type": "assistant", "uuid": "123e4567-e89b-12d3-a456-426614174000", "isSidechain": false,
		"message": map[string]any{"role": "assistant", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": "done"}}},
	}
	if ref, ok := sessionprobe.ClaudeResultEventRef(artifactDoc); !ok || ref == "" {
		r.check("Claude 结果事件键：完整收尾记录可生成键", false, "未生成")
	} else {
		r.check("Claude 结果事件键：完整收尾记录可生成键", true, "")
	}
	apps := &installed.Apps{CLIs: map[string]bool{"codex": true}, Bundles: map[string]bool{}, CanProveAbsence: false, Warmed: true}
	cold := &installed.Apps{}
	coldValue := cold.IsInstalled([]string{"com.example.gui"}, []string{"codex"})
	warmValue := apps.IsInstalled(nil, []string{"codex"})
	r.check("装机探测：缓存未热给「未核实」、命中才给「已安装」、缺应用包证据不判「未安装」", coldValue == nil && warmValue != nil && *warmValue, fmt.Sprintf("cold=%v warm=%v", coldValue, warmValue))
	installedValue := apps.IsInstalled([]string{"com.example.gui"}, nil)
	r.check("没有否定证据的 GUI 档案 ⇒ 未核实（不是未安装）", installedValue == nil, fmt.Sprintf("%v", installedValue))
	unknown := apps.IsInstalled(nil, []string{"absent"})
	r.check("PATH 扫不到且没有 bundle ⇒ 明确未安装", unknown != nil && !*unknown, fmt.Sprintf("%v", unknown))
	return r.finish()
}
