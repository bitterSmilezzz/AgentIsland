package plan

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

const (
	// ConfigCap bounds the settings file we are willing to rewrite.
	ConfigCap = 256 * 1024
	// BackupLimit bounds how many hook configuration backups are kept.
	BackupLimit = 20
)

// Owner is the hook entry this tool installed. It is stored beside the backups
// so an unrelated user hook with the same shape is never claimed.
type Owner struct {
	SchemaVersion int    `json:"schema_version"`
	Command       string `json:"command"`
}

// CredentialKey reports whether a settings key names a credential.
func CredentialKey(key string) bool {
	var normalized strings.Builder
	for _, r := range key {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			normalized.WriteRune(r | 0x20)
		}
	}
	name := normalized.String()
	for _, needle := range []string{"apikey", "accesstoken", "authtoken", "password", "secret", "credential", "authorization", "privatekey", "clienttoken"} {
		if strings.Contains(name, needle) {
			return true
		}
	}
	return false
}

func emptyValue(value any) bool {
	if value == nil {
		return true
	}
	switch typed := value.(type) {
	case string:
		return typed == ""
	case map[string]any:
		return len(typed) == 0
	case []any:
		return len(typed) == 0
	}
	return false
}

func envReference(value string) bool {
	name := ""
	if strings.HasPrefix(value, "env:") {
		name = strings.TrimPrefix(value, "env:")
	} else if strings.HasPrefix(value, "$"+"{") && strings.HasSuffix(value, "}") {
		name = strings.TrimSuffix(strings.TrimPrefix(value, "$"+"{"), "}")
	}
	if name == "" || len(name) > 80 {
		return false
	}
	for index, b := range []byte(name) {
		if b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' {
			continue
		}
		if index > 0 && b >= '0' && b <= '9' {
			continue
		}
		return false
	}
	return true
}

// SafeConfig rejects credential-shaped values and literal env contents. A
// reference such as env:NAME or a dollar-brace variable is allowed.
func SafeConfig(value any, inEnv bool) bool {
	if inEnv {
		if _, ok := value.(map[string]any); !ok {
			return false
		}
	}
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			if CredentialKey(key) && !emptyValue(item) {
				if text, ok := item.(string); !ok || !envReference(text) {
					return false
				}
			}
			if inEnv && !emptyValue(item) {
				if text, ok := item.(string); !ok || !envReference(text) {
					return false
				}
			}
			if !SafeConfig(item, key == "env") {
				return false
			}
		}
		return true
	case []any:
		for _, item := range typed {
			if !SafeConfig(item, inEnv) {
				return false
			}
		}
		return true
	case string:
		return !promptsKnownPrivate(typed)
	}
	return true
}

// DecodeSettings reads a Claude settings document, rejecting duplicate keys.
func DecodeSettings(body []byte) (map[string]any, error) {
	if len(body) > ConfigCap {
		return nil, errors.New("invalid")
	}
	value := map[string]any{}
	if err := decodeStrict(body, &value); err != nil {
		return nil, errors.New("invalid")
	}
	if !SafeConfig(value, false) {
		return nil, errors.New("private")
	}
	return value, nil
}

// EncodeSettings renders the document in the same pretty shape Claude uses.
func EncodeSettings(value map[string]any) ([]byte, error) {
	body, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, errors.New("invalid")
	}
	body = append(body, byte(10))
	if len(body) > ConfigCap {
		return nil, errors.New("invalid")
	}
	return body, nil
}

// HookEntry returns the command hook this tool installs.
//
// The shape is platform-specific because the two shells disagree about what a
// command string means. See hookEntryFor.
func HookEntry(command string) map[string]any {
	return hookEntryFor(command)
}

// OwnerEntry is the hook entry that belongs to this tool. Owner records the
// whole entry rather than only the command string, because the two platforms
// spell the same hook differently: POSIX passes one shell string, while Windows
// needs exec form (command + args) for a real executable, since PowerShell
// prints a command that is only a quoted string instead of running it.
type OwnerEntry map[string]any

// entryMatches reports whether item is the entry this store installs.
//
// Both shapes are accepted on purpose. Records written before the split hold a
// single POSIX command string, and they must stay recognisable, removable and
// restorable: an upgrade that silently orphaned them would leave a hook the tool
// can no longer remove.
func entryMatches(item any, command string) bool {
	if sameJSON(item, HookEntry(command)) {
		return true
	}
	record, ok := item.(map[string]any)
	if !ok {
		return false
	}
	if text, _ := record["command"].(string); text != command {
		return false
	}
	return strings.Contains(command, receiverFlag)
}

func hookGroups(value map[string]any) ([]any, error) {
	raw, present := value["hooks"]
	if !present {
		return nil, nil
	}
	hooks, ok := raw.(map[string]any)
	if !ok {
		return nil, errors.New("invalid")
	}
	raw, present = hooks["PreToolUse"]
	if !present {
		return nil, nil
	}
	rows, ok := raw.([]any)
	if !ok {
		return nil, errors.New("invalid")
	}
	return rows, nil
}

// receiverFlag is the argument that makes a hook entry ours.
const receiverFlag = "--claude-plan-hook"

// carriesReceiverFlag reports whether an entry invokes the receiver, in either
// half of the shape. Windows exec form keeps the flag in "args" and puts only
// the program path in "command", so reading "command" alone would miss every
// hook this tool installs there — it counted zero reserved entries, and an
// installed hook then reported itself as absent.
func carriesReceiverFlag(entry map[string]any) bool {
	if text, _ := entry["command"].(string); strings.Contains(text, receiverFlag) {
		return true
	}
	argv, _ := entry["args"].([]any)
	for _, item := range argv {
		if text, _ := item.(string); strings.Contains(text, receiverFlag) {
			return true
		}
	}
	return false
}

// HookInstalled reports whether exactly one owned hook is installed. Unknown
// extra hooks carrying the receiver flag are an ownership conflict.
func HookInstalled(value map[string]any, owner *Owner, command string) (bool, error) {
	rows, err := hookGroups(value)
	if err != nil {
		return false, err
	}
	matches, reserved := 0, 0
	for _, group := range rows {
		object, ok := group.(map[string]any)
		if !ok {
			return false, errors.New("invalid")
		}
		items, ok := object["hooks"].([]any)
		if !ok {
			return false, errors.New("invalid")
		}
		for _, item := range items {
			entry, _ := item.(map[string]any)
			if carriesReceiverFlag(entry) {
				reserved++
			}
			if owner != nil && owner.SchemaVersion == 1 {
				if matcher, _ := object["matcher"].(string); matcher == "ExitPlanMode" && entryMatches(item, owner.Command) {
					matches++
				}
			}
		}
	}
	if reserved == 0 {
		return false, nil
	}
	if reserved == 1 && matches == 1 {
		return true, nil
	}
	return false, errors.New("ownership")
}

// EditHooks adds or removes exactly the hook group this tool owns. Unknown
// group metadata and unrelated groups survive.
func EditHooks(value map[string]any, enable bool, command string) (map[string]any, error) {
	if enable {
		hooks, ok := value["hooks"].(map[string]any)
		if !ok {
			if _, present := value["hooks"]; present {
				return nil, errors.New("invalid")
			}
			hooks = map[string]any{}
			value["hooks"] = hooks
		}
		rows, ok := hooks["PreToolUse"].([]any)
		if !ok {
			if _, present := hooks["PreToolUse"]; present {
				return nil, errors.New("invalid")
			}
			rows = []any{}
		}
		group := map[string]any{"matcher": "ExitPlanMode", "hooks": []any{HookEntry(command)}}
		hooks["PreToolUse"] = append(rows, group)
		return value, nil
	}
	hooks, _ := value["hooks"].(map[string]any)
	if hooks == nil {
		return value, nil
	}
	rows, _ := hooks["PreToolUse"].([]any)
	if rows == nil {
		return value, nil
	}
	for _, group := range rows {
		object, ok := group.(map[string]any)
		if !ok {
			continue
		}
		if matcher, _ := object["matcher"].(string); matcher != "ExitPlanMode" {
			continue
		}
		items, _ := object["hooks"].([]any)
		kept := []any{}
		for _, item := range items {
			if !entryMatches(item, command) {
				kept = append(kept, item)
			}
		}
		object["hooks"] = kept
	}
	keptRows := []any{}
	for _, group := range rows {
		if sameJSON(group, map[string]any{"matcher": "ExitPlanMode", "hooks": []any{}}) {
			continue
		}
		keptRows = append(keptRows, group)
	}
	hooks["PreToolUse"] = keptRows
	return value, nil
}

func sameJSON(left, right any) bool {
	encodedLeft, err := json.Marshal(left)
	if err != nil {
		return false
	}
	encodedRight, err := json.Marshal(right)
	if err != nil {
		return false
	}
	return bytes.Equal(encodedLeft, encodedRight)
}
