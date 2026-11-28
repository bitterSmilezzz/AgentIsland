package wirejson

import (
	"bytes"
	"encoding/json"
	"regexp"
)

// Go escapes these two Unicode separators even with HTML escaping disabled.
// Match complete escape sequences so a literal backslash is preserved.
var escapes = regexp.MustCompile(`\\(u202[89]|.)`)

func Encode(value any, indent string) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if indent != "" {
		encoder.SetIndent("", indent)
	}
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return escapes.ReplaceAllFunc(buffer.Bytes(), func(escape []byte) []byte {
		switch string(escape) {
		case `\u2028`:
			return []byte("\u2028")
		case `\u2029`:
			return []byte("\u2029")
		default:
			return escape
		}
	}), nil
}
