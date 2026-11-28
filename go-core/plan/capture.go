// Package plan holds the read-only Claude plan capture: the hook protocol, the
// ephemeral memory cache and the event binding that decides which transcript
// event a captured body belongs to.
package plan

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"agentisland.local/core/prompts"
)

const (
	// MaxBody bounds the size of one captured plan body.
	MaxBody = 64 * 1024
	// MaxInput bounds the size of one hook payload.
	MaxInput = 512 * 1024
	// MaxItems bounds how many captures are retained.
	MaxItems = 32
	// MaxBytes bounds the total size of the retained bodies.
	MaxBytes = 2 * 1024 * 1024
	// TTL bounds how long a captured body stays readable.
	TTL = 15 * time.Minute
)

// Error names the reason a capture was refused.
type Error string

// Error implements the error interface.
func (e Error) Error() string {
	return string(e)
}

const (
	ErrorDisabled      Error = "disabled"
	ErrorInvalid       Error = "invalid"
	ErrorPrivate       Error = "private"
	ErrorSource        Error = "source"
	ErrorSourceMissing Error = "source missing"
	ErrorConflict      Error = "conflict"
	ErrorInput         Error = "input"
	ErrorUnavailable   Error = "unavailable"
	ErrorRejected      Error = "rejected"
)

// Receipt states what happened to an ingested payload.
type Receipt string

const (
	ReceiptCaptured  Receipt = "captured"
	ReceiptDuplicate Receipt = "duplicate"
)

func digest(bytes []byte) string {
	sum := sha256.Sum256(bytes)
	return hex.EncodeToString(sum[:])
}

func validID(id string) bool {
	if strings.TrimSpace(id) == "" || len(id) > 256 {
		return false
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// sessionID accepts only a canonical, non-nil UUID.
func sessionID(id string) (string, bool) {
	if len(id) != 36 || id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' {
		return "", false
	}
	nonZero := false
	for index, r := range id {
		if index == 8 || index == 13 || index == 18 || index == 23 {
			continue
		}
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return "", false
		}
		if r != '0' {
			nonZero = true
		}
	}
	if !nonZero {
		return "", false
	}
	return id, true
}

func private(input map[string]any) bool {
	for _, key := range []string{"isSecret", "is_secret"} {
		if value, present := input[key]; present {
			if flag, ok := value.(bool); !ok || flag {
				return true
			}
		}
	}
	return false
}

// plainInput removes the plan body and its file path before hashing, so the
// identity of an input does not depend on the body it carries.
func plainInput(input map[string]any) map[string]any {
	object := make(map[string]any, len(input))
	for key, value := range input {
		object[key] = value
	}
	delete(object, "plan")
	delete(object, "planFilePath")
	return object
}

type payload struct {
	path      string
	session   string
	call      string
	inputHash string
	body      string
	rejected  bool
}

// parsePayload reads one hook payload. The body is only kept when the payload
// is not marked secret and the body itself is not a known credential shape.
func parsePayload(body []byte) (payload, error) {
	if len(body) > MaxInput {
		return payload{}, ErrorInvalid
	}
	var document map[string]any
	if err := decodeStrict(body, &document); err != nil {
		return payload{}, ErrorInvalid
	}
	if textOf(document["hook_event_name"]) != "PreToolUse" {
		return payload{}, ErrorInvalid
	}
	if textOf(document["tool_name"]) != "ExitPlanMode" {
		return payload{}, ErrorInvalid
	}
	session, ok := sessionID(textOf(document["session_id"]))
	if !ok {
		return payload{}, ErrorInvalid
	}
	call := textOf(document["tool_use_id"])
	if !validID(call) {
		return payload{}, ErrorInvalid
	}
	path := textOf(document["transcript_path"])
	if path == "" || len(path) > 4096 {
		return payload{}, ErrorInvalid
	}
	for _, r := range path {
		if r < 0x20 || r == 0x7f {
			return payload{}, ErrorInvalid
		}
	}
	input, ok := document["tool_input"].(map[string]any)
	if !ok {
		return payload{}, ErrorInvalid
	}
	planText, ok := input["plan"].(string)
	if !ok || strings.TrimSpace(planText) == "" || len(planText) > MaxBody {
		return payload{}, ErrorInvalid
	}
	encoded, err := json.Marshal(plainInput(input))
	if err != nil {
		return payload{}, ErrorInvalid
	}
	permitted := !private(document) && !private(input) && !prompts.KnownPrivate(planText)
	return payload{
		path:      path,
		session:   session,
		call:      digest([]byte(call)),
		inputHash: digest(encoded),
		body:      planText,
		rejected:  !permitted,
	}, nil
}

func textOf(value any) string {
	text, _ := value.(string)
	return text
}
