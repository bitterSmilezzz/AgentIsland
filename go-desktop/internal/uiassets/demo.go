package uiassets

// demoEngineState is the synthetic, clearly-labelled state used by --demo and
// the native motion probe. It never claims to be sampled from this machine.
func demoSnapshot(id, name, emoji, level, label, action string, tokens int64, cost float64) map[string]any {
	return map[string]any{
		"id": id, "name": name, "glyph": "", "emoji": emoji,
		"level": level, "level_label": label,
		"observability": map[string]any{
			"code": "observed", "summary": "结论可信",
			"evidence": []any{"本轮读到了会话强语义（" + label + "）"},
		},
		"is_hung": nil,
		"health": map[string]any{
			"score": 100, "grade": "partial", "gradeLabel": "观测不全",
			"summary":    "已测维度无异常，死锁/僵卡本轮未评估",
			"issues":     []any{},
			"suggestion": "死锁/僵卡本轮未评估，这一档分数不等于全清；持续观测请用灵动岛工作台或 `agentisland top`",
		},
		"process_running": true, "installed": true, "cpu_percent": 34.0,
		"work_stats": map[string]any{
			"totalWorkTime": 0.0, "taskCount": 0, "averageDuration": 0.0, "maxDuration": 0.0,
			"formattedTotalTime": "0秒", "formattedAverageDuration": "—",
		},
		"provenance": nil, "provenance_suffix": "",
		"memory_bytes": 450887680, "memory_text": "430M", "last_activity_text": "—",
		"token_usage": map[string]any{"tokens24h": tokens, "tokens_total": tokens * 23, "cost24h": cost, "cost_total": cost * 23, "cost_estimated": true},
		"pid":         0, "current_action": action, "subagent_count": 0,
		"session_probe_health": nil, "background_tasks": []any{}, "subagents": []any{}, "token_breakdown": nil,
	}
}

func demoEngineState(edge, shell string) map[string]any {
	return map[string]any{
		"snapshots": []any{
			demoSnapshot("claude", "Claude", "🧠", "attention", "待确认", "需要确认: …ift test", 12080000, 0.8628571428571429),
			demoSnapshot("codex", "ChatGPT / Codex", "🤖", "idle", "空闲", "", 0, 0),
		},
		"grand_total": map[string]any{"tokens24h": 12080000, "tokens_total": 277840000, "cost24h": 0.8628571428571429, "cost_total": 862.8571428571429, "cost_estimated": true},
		"latest_event": map[string]any{
			"id": "demo-attention", "agent_id": "claude", "agent_name": "dim",
			"event_type": "attention", "timestamp": 1, "message": "需要确认: 是否允许执行 swift test",
			"detail":   "会话请求执行 shell 命令 swift test，等待用户批准。可在岛内直达终端或忽略。",
			"duration": 0.0, "externally_delivered": false,
		},
		"session_navigation": map[string]any{}, "event_navigation": map[string]any{},
		"pending_events": 0, "recent_outbound": []any{},
		"dock_edge": edge, "shell_mode": shell, "sidebar_edge": "right", "sidebar_width": 320.0,
		"appearance": "system", "any_working": false, "has_attention": true, "demo": true,
		"notify_latency": latencySummary(), "notify_outbound_latency": latencySummary(), "notify_persistence": map[string]any{"enabled": false, "healthy": false, "pending": false, "saved": false, "blocked": false, "error": nil, "generation": 0, "attempted_generation": 0, "saved_generation": 0, "failures": 0},
		"notify_unacked": 1, "notify_duplicates": 0, "notify_conflicts": 0, "notify_evicted": 0, "notify_restored": 0,
	}
}

func latencySummary() map[string]any {
	return map[string]any{"samples": 0, "p95Ms": nil, "discarded": 0, "verdictAvailable": false, "meetsTarget": nil}
}

func demoReport() map[string]any {
	hourly := make([]any, 0, 24)
	for index := 0; index < 24; index++ {
		hourly = append(hourly, []any{int64(index) * 3600000, int64(400000)})
	}
	models := []map[string]any{{"model": "codex-5", "tokens": 5340000, "cost": 6.10, "cost_estimated": true}}
	return map[string]any{
		"usage":     map[string]any{"tokens24h": 12080000, "tokens_total": 277840000, "cost24h": 0.8628571428571429, "cost_total": 862.8571428571429, "cost_estimated": true},
		"models24h": models, "models_total": models,
		"hourly30d": hourly,
	}
}
