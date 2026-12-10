package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/events"
	"agentisland.local/desktop/internal/engine"
)

func TestAuditMarkdownUsesQueueOrderAndEngineTotal(t *testing.T) {
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	queue := events.NewQueue()
	question := "Pick a mode | then confirm"
	rows := []events.Event{
		{ID: "attention", AgentName: "Codex", EventType: "attention", Message: &question, Timestamp: now.UnixMilli()},
		{ID: "completion", AgentName: "Claude", EventType: "completed", Duration: 75, Timestamp: now.Add(-time.Minute).UnixMilli()},
	}
	for i := 2; i <= 20; i++ {
		msg := fmt.Sprintf("Pending reminder %02d", i)
		rows = append(rows, events.Event{ID: fmt.Sprintf("queued-%02d", i), AgentName: "Codex", EventType: "attention", Message: &msg, Timestamp: now.UnixMilli()})
	}
	for _, event := range rows {
		if err := queue.Push(event); err != nil {
			t.Fatal(err)
		}
	}

	state := engine.State{
		Snapshots:  []engine.Snapshot{{Name: "Codex", TokenUsage: &engine.TokenUsage{Tokens24h: 100, Cost24h: 0.25}}},
		GrandTotal: &engine.TokenUsage{Tokens24h: 900, Cost24h: 1.25},
	}
	content := auditMarkdown(state, queue, now).Content
	if !strings.Contains(content, "900 tokens ($1.25)") || !strings.Contains(content, "下表逐条相加为 100 tokens") {
		t.Fatalf("report did not use the engine aggregate:\n%s", content)
	}
	first := strings.Index(content, "Pick a mode \\| then confirm")
	second := strings.Index(content, "| Claude | 任务完成 | 1分15秒 |")
	if first < 0 || second <= first || !strings.Contains(content, "Pending reminder 19") || strings.Contains(content, "Pending reminder 20") {
		t.Fatalf("report did not show the first 20 queued events in display order:\n%s", content)
	}

	queue.Ack()
	content = auditMarkdown(state, queue, now).Content
	if strings.Contains(content, "Pick a mode") || !strings.Contains(content, "Pending reminder 20") {
		t.Fatalf("report did not follow queue acknowledgement:\n%s", content)
	}
	for range 20 {
		queue.Ack()
	}
	if content = auditMarkdown(state, queue, now).Content; strings.Contains(content, "近期生命周期与告警事件流水") {
		t.Fatalf("empty queue emitted an event section:\n%s", content)
	}
}
