package uiassets

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentisland.local/core/agents"
	"agentisland.local/core/events"
)

func TestOpenAgentSessionUsesCatalogTarget(t *testing.T) {
	api := fixtureAPI(t, 0)
	root := t.TempDir()
	sessions := filepath.Join(root, "codex", "sessions", "2026", "01", "01")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	id := "11111111-1111-1111-1111-111111111111"
	file := filepath.Join(sessions, "rollout-"+id+".jsonl")
	header := "{\"type\":\"session_meta\",\"payload\":{\"id\":\"" + id + "\"}}"
	if err := os.WriteFile(file, []byte(header+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	api.CodexHome = filepath.Join(root, "codex")
	var launched *agents.Target
	api.LaunchSession = func(target agents.Target) error {
		copy := target
		launched = &copy
		return nil
	}
	opened := layoutCall(api, "open_agent_session", `{"agent":"codex"}`)
	if opened.Code != http.StatusOK || launched == nil || launched.URL == nil {
		t.Fatalf("open: %d %s", opened.Code, opened.Body.String())
	}
	if !strings.Contains(*launched.URL, id) {
		t.Fatalf("url: %s", *launched.URL)
	}
	expected := *launched.URL
	matched := layoutCall(api, "open_agent_session", `{"agent":"codex","expectedUrl":"`+expected+`"}`)
	if matched.Code != http.StatusOK {
		t.Fatalf("matched: %d %s", matched.Code, matched.Body.String())
	}
	stale := layoutCall(api, "open_agent_session", `{"agent":"codex","expectedUrl":"codex://threads/00000000-0000-0000-0000-000000000000"}`)
	if stale.Code != http.StatusBadRequest || !strings.Contains(stale.Body.String(), "对应会话已更新") {
		t.Fatalf("stale: %d %s", stale.Code, stale.Body.String())
	}
	staleEvent := layoutCall(api, "open_agent_session", `{"agent":"codex","event":"missing"}`)
	if staleEvent.Code != http.StatusBadRequest || !strings.Contains(staleEvent.Body.String(), "这条提醒已更新，请重试") {
		t.Fatalf("stale event: %d %s", staleEvent.Code, staleEvent.Body.String())
	}
	var decoded map[string]any
	if err := json.Unmarshal(opened.Body.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["bundleId"] != "com.openai.codex" || decoded["exactSession"] != true {
		t.Fatalf("target: %+v", decoded)
	}
}

func TestOpenAgentSessionKeepsQueuedTarget(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.TaskEvents = events.NewQueue()
	profile, _ := agents.Find("codex")
	firstPath := "rollout-11111111-1111-1111-1111-111111111111.jsonl"
	secondPath := "rollout-22222222-2222-2222-2222-222222222222.jsonl"
	first := agents.Resolve(profile, &firstPath)
	second := agents.Resolve(profile, &secondPath)
	for _, event := range []events.Event{
		{ID: "first", AgentID: "codex", Target: first},
		{ID: "second", AgentID: "codex", Target: second},
		{ID: "external", AgentID: "codex", ExternallyDelivered: true},
	} {
		if err := api.TaskEvents.Push(event); err != nil {
			t.Fatal(err)
		}
	}
	var launches []agents.Target
	api.LaunchSession = func(target agents.Target) error {
		launches = append(launches, target)
		return nil
	}
	call := func(agent, event string, url *string) (int, string) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"agent": agent, "event": event, "expectedUrl": url})
		if err != nil {
			t.Fatal(err)
		}
		result := layoutCall(api, "open_agent_session", string(body))
		return result.Code, result.Body.String()
	}
	for _, request := range []struct {
		agent string
		url   *string
		want  string
	}{
		{"claude", first.URL, "这条提醒已更新，请重试"},
		{"codex", second.URL, "对应会话已更新，请重新点击"},
	} {
		if code, body := call(request.agent, "first", request.url); code != http.StatusBadRequest || !strings.Contains(body, request.want) || len(launches) != 0 {
			t.Fatalf("mismatched identity or URL: %d %s launches=%d", code, body, len(launches))
		}
	}
	if code, body := call("codex", "second", second.URL); code != http.StatusOK || !strings.Contains(body, *second.URL) {
		t.Fatalf("pending event: %d %s", code, body)
	}
	if code, body := call("codex", "first", nil); code != http.StatusOK || !strings.Contains(body, *first.URL) {
		t.Fatalf("head event: %d %s", code, body)
	}
	api.TaskEvents.Ack()
	if code, body := call("codex", "first", first.URL); code != http.StatusBadRequest || !strings.Contains(body, "这条提醒已更新，请重试") || len(launches) != 2 {
		t.Fatalf("dismissed event: %d %s launches=%d", code, body, len(launches))
	}
	if code, body := call("codex", "external", nil); code != http.StatusOK || len(launches) != 3 || launches[2].ExactSession || launches[2].URL != nil || *launches[2].BundleID != "com.openai.codex" {
		t.Fatalf("external event fallback: %d %s launches=%+v", code, body, launches)
	}
}
