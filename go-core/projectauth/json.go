package projectauth

import (
	"bytes"
	"encoding/json"
	"io"
)

// jsonObject preserves the exact field names and refuses duplicate keys.
func jsonObject(body []byte) (map[string]json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	if first, err := decoder.Token(); err != nil || first != json.Delim('{') {
		return nil, ErrCorrupt
	}
	fields := make(map[string]json.RawMessage)
	for decoder.More() {
		token, err := decoder.Token()
		name, ok := token.(string)
		if err != nil || !ok {
			return nil, ErrCorrupt
		}
		if _, exists := fields[name]; exists {
			return nil, ErrCorrupt
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, ErrCorrupt
		}
		fields[name] = value
	}
	if last, err := decoder.Token(); err != nil || last != json.Delim('}') {
		return nil, ErrCorrupt
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, ErrCorrupt
	}
	return fields, nil
}

func exactFields(fields map[string]json.RawMessage, required []string, optional ...string) bool {
	matched := 0
	for _, name := range required {
		value, present := fields[name]
		if !present || string(value) == "null" {
			return false
		}
		matched++
	}
	for _, name := range optional {
		if _, present := fields[name]; present {
			matched++
		}
	}
	return matched == len(fields)
}

// Go's fixed array decoder pads short arrays and truncates long ones.
func validByteArray(body []byte, size int) bool {
	var values []*uint8
	if json.Unmarshal(body, &values) != nil || len(values) != size {
		return false
	}
	for _, value := range values {
		if value == nil {
			return false
		}
	}
	return true
}
