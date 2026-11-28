package render

import (
	"bytes"
	"encoding/json"
)

// MarshalDocument renders Rust-compatible pretty JSON: two-space indent, no
// HTML escaping. encoding/json escapes & < > by default, which would make our
// bytes differ from serde_json for no benefit.
func MarshalDocument(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}
