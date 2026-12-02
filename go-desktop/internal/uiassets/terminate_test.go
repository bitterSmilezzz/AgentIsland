package uiassets

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// TestTerminateRefusalReasonsReachTheCaller pins the contract the interface
// depends on.
//
// The health text tells the user to click「终止逃生舱」. A command that answers
// with nothing makes every outcome look alike: terminated, process already
// gone, pid reused by another program, or a build with no hook. So each
// refusal has to arrive as words, and the wire keys have to be the lowercase
// ones the interface reads — Go's default would capitalise them and the
// interface would silently see undefined.
func TestTerminateRefusalReasonsReachTheCaller(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.TerminateAgent = func(agent string, pid *int) TerminateReceipt {
		if pid == nil {
			return TerminateReceipt{Reason: "没有进程号"}
		}
		return TerminateReceipt{Reason: "进程与档案不匹配"}
	}

	refused := layoutCall(api, "terminate_agent", `{"pid":4242,"agent_id":"codex"}`)
	if refused.Code != http.StatusOK {
		t.Fatalf("a refusal is still an answer: %d %s", refused.Code, refused.Body.String())
	}
	if !strings.Contains(refused.Body.String(), "进程与档案不匹配") {
		t.Fatalf("the refusal must reach the caller: %s", refused.Body.String())
	}
	var shape map[string]any
	if err := json.Unmarshal(refused.Body.Bytes(), &shape); err != nil {
		t.Fatalf("the receipt must be json: %v", err)
	}
	for _, key := range []string{"terminated", "reason"} {
		if _, ok := shape[key]; !ok {
			t.Fatalf("the wire key %q is what the interface reads: %s", key, refused.Body.String())
		}
	}
	if _, ok := shape["Terminated"]; ok {
		t.Fatalf("capitalised keys would be invisible to the interface: %s", refused.Body.String())
	}
	if terminated, _ := shape["terminated"].(bool); terminated {
		t.Fatalf("a refusal must not claim termination: %s", refused.Body.String())
	}

	// No hook means this build cannot terminate anything, and it must say so
	// rather than answer with a shape that reads as a silent success.
	absent := fixtureAPI(t, 0)
	noHook := layoutCall(absent, "terminate_agent", `{"pid":4242,"agent_id":"codex"}`)
	if noHook.Code != http.StatusOK || !strings.Contains(noHook.Body.String(), "没有接入终止通道") {
		t.Fatalf("absent hook: %d %s", noHook.Code, noHook.Body.String())
	}
}
