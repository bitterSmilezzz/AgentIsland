package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

// TestChatToolCallSurvivesTheGateway pins the tool-call stub case from the
// unified plan's eight: a response carrying tool_calls must reach the client
// whole.
//
// The conversion layer has its own tool-call coverage, but that layer never
// touches HTTP, the ledger or the credential rewrite. A gateway that buffered,
// re-serialised or dropped the tool payload would pass every convert test and
// still hand the client a reply it cannot act on — the tool name, the id and
// the arguments are what the caller executes.
func TestChatToolCallSurvivesTheGateway(t *testing.T) {
	const toolReply = `{"id":"c1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{\\"id\\":\\"42\\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, toolReply)
	}))
	defer up.Close()

	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolChat))
	body := `{"model":"m","messages":[{"role":"user","content":"look it up"}],"tools":[{"type":"function","function":{"name":"lookup"}}]}`
	w := serveNoRedact(s, req(body))
	if w.Code != http.StatusOK {
		t.Fatalf("tool call request refused: %d %q", w.Code, w.Body.String())
	}
	out := w.Body.String()
	for _, want := range []string{"tool_calls", "call_1", "lookup", "42"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the tool call lost %q on the way through: %s", want, out)
		}
	}
	if !strings.Contains(out, "tool_calls") || !strings.Contains(w.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("content type or payload shape changed: %q %q", w.Header().Get("Content-Type"), out)
	}
}
