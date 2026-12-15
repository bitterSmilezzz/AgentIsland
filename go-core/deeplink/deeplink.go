// Package deeplink parses the agentisland:// URL scheme. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/deeplink.rs.
//
// Parse only, no execution: doing anything with an action (opening a window,
// switching a page) belongs to the interface layer.
//
// Three hard rules from the Swift/Rust originals:
//   - a notify target must resolve to a known agent profile; an arbitrary
//     string would become an event identity for an agent that does not exist;
//   - a deep link never writes the clipboard and never kills a process;
//   - an unknown verb returns no action instead of guessing the nearest one.
package deeplink

import (
	"strconv"
	"strings"
)

// Scheme is the URL scheme name, same as CFBundleURLSchemes.
const Scheme = "agentisland"

// ActionKind is what a deep link asks for.
type ActionKind string

const (
	ActionToggle        ActionKind = "toggle"
	ActionExpand        ActionKind = "expand"
	ActionCollapse      ActionKind = "collapse"
	ActionAgent         ActionKind = "agent"
	ActionAnalytics     ActionKind = "analytics"
	ActionToolbox       ActionKind = "toolbox"
	ActionWorkbench     ActionKind = "workbench"
	ActionWorkbenchHide ActionKind = "workbench-hide"
	ActionSettings      ActionKind = "settings"
	ActionClean         ActionKind = "clean"
	ActionExport        ActionKind = "export"
	ActionNotify        ActionKind = "notify"
)

// Action is one parsed deep link.
type Action struct {
	Kind ActionKind
	// AgentID is set for Kind == ActionAgent.
	AgentID string
	// Tab is set for Kind == ActionSettings (defaults to "general").
	Tab string
	// Notify fields are set for Kind == ActionNotify.
	Agent   string
	Type    string
	Message string
	Detail  string
}

// RevealsWindow says whether this action needs to bring a window up.
// Settings is its own window (the island keeps its shape) and notify only
// adds an event to the island — neither should interrupt the user.
func (a Action) RevealsWindow() bool {
	switch a.Kind {
	case ActionSettings, ActionNotify, ActionWorkbenchHide:
		return false
	}
	return true
}

// Parse parses an agentisland:// URL. ok=false means the scheme is wrong or
// the verb is not recognised.
//
// Shape: agentisland://<verb>[?k=v&...]. The host part is the verb (like
// URL.host in Swift); doubling the slash (agentisland:///toggle) is tolerated
// because the path falls through the same slot.
func Parse(url string) (Action, bool) {
	rest, ok := stripScheme(url)
	if !ok {
		return Action{}, false
	}
	head, query, found := strings.Cut(rest, "?")
	if !found {
		query = ""
	}
	head = strings.ToLower(strings.TrimLeft(head, "/"))
	if head == "" {
		return Action{}, false
	}
	params := parseQuery(query)

	switch head {
	case "toggle":
		return Action{Kind: ActionToggle}, true
	case "expand":
		return Action{Kind: ActionExpand}, true
	case "collapse":
		return Action{Kind: ActionCollapse}, true
	case "analytics":
		return Action{Kind: ActionAnalytics}, true
	case "toolbox":
		return Action{Kind: ActionToolbox}, true
	case "workbench":
		return Action{Kind: ActionWorkbench}, true
	case "workbench-hide":
		return Action{Kind: ActionWorkbenchHide}, true
	case "clean":
		return Action{Kind: ActionClean}, true
	case "export":
		return Action{Kind: ActionExport}, true
	case "agent":
		id, present := params["id"]
		id = strings.TrimSpace(id)
		if !present || id == "" {
			return Action{}, false
		}
		return Action{Kind: ActionAgent, AgentID: id}, true
	case "settings":
		tab := params["tab"]
		if tab == "" {
			tab = "general"
		}
		return Action{Kind: ActionSettings, Tab: tab}, true
	case "notify":
		kind := params["type"]
		if kind == "" {
			kind = "attention"
		}
		return Action{
			Kind:    ActionNotify,
			Agent:   params["agent"],
			Type:    kind,
			Message: params["message"],
			Detail:  params["detail"],
		}, true
	}
	return Action{}, false
}

// stripScheme strips the scheme case-insensitively but keeps the rest as-is:
// the scheme is not case sensitive, the path after it is.
func stripScheme(url string) (string, bool) {
	prefix := Scheme + "://"
	if len(url) >= len(prefix) && strings.EqualFold(url[:len(prefix)], prefix) {
		return url[len(prefix):], true
	}
	return "", false
}

func parseQuery(query string) map[string]string {
	params := map[string]string{}
	for _, pair := range strings.Split(query, "&") {
		if pair == "" {
			continue
		}
		k, v, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		// Later duplicate keys win, matching the HashMap insert of the original.
		params[percentDecode(k)] = percentDecode(v)
	}
	return params
}

// percentDecode decodes %XX escapes. An escape that is not two hex digits is
// left exactly as written — dropping it would turn an id that should be
// refused into a different, seemingly valid one.
func percentDecode(raw string) string {
	out := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); {
		if raw[i] == '%' && i+2 < len(raw) {
			if b, err := strconv.ParseUint(raw[i+1:i+3], 16, 8); err == nil {
				out = append(out, byte(b))
				i += 3
				continue
			}
		}
		out = append(out, raw[i])
		i++
	}
	return strings.ToValidUTF8(string(out), "\uFFFD")
}

// NotifyTarget is the resolved destination of a notify deep link.
type NotifyTarget struct {
	Agent   string
	Type    string
	Message string
	Detail  string
}

// ResolveNotify resolves a notify action's agent against the known profile ids.
// This is the only layer that can refuse: a bogus agent must not become an
// event identity for an agent that does not exist.
func ResolveNotify(action Action, knownIDs []string) (NotifyTarget, bool) {
	if action.Kind != ActionNotify {
		return NotifyTarget{}, false
	}
	needle := strings.ToLower(strings.TrimSpace(action.Agent))
	if needle == "" {
		return NotifyTarget{}, false
	}
	for _, id := range knownIDs {
		if strings.ToLower(id) == needle {
			return NotifyTarget{Agent: id, Type: action.Type, Message: action.Message, Detail: action.Detail}, true
		}
	}
	return NotifyTarget{}, false
}
