package plan

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// decodeStrict reads JSON and rejects duplicate keys at every depth. A
// last-key-wins parser could otherwise change the identity of an event.
func decodeStrict(body []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	value, err := decodeStrictValue(decoder)
	if err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing content")
	}
	return assignStrict(target, value)
}

func decodeStrictValue(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return token, nil
	}
	switch delimiter {
	case '{':
		return decodeStrictObject(decoder)
	case '[':
		return decodeStrictArray(decoder)
	default:
		return nil, errors.New("unexpected delimiter")
	}
}

func decodeStrictObject(decoder *json.Decoder) (any, error) {
	object := map[string]any{}
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyToken.(string)
		if !ok {
			return nil, errors.New("object key required")
		}
		if _, duplicate := object[key]; duplicate {
			return nil, errors.New("duplicate key")
		}
		value, err := decodeStrictValue(decoder)
		if err != nil {
			return nil, err
		}
		object[key] = value
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	return object, nil
}

func decodeStrictArray(decoder *json.Decoder) (any, error) {
	array := []any{}
	for decoder.More() {
		value, err := decodeStrictValue(decoder)
		if err != nil {
			return nil, err
		}
		array = append(array, value)
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	return array, nil
}

func assignStrict(target any, value any) error {
	switch pointer := target.(type) {
	case *map[string]any:
		object, ok := value.(map[string]any)
		if !ok {
			return errors.New("object target required")
		}
		*pointer = object
		return nil
	case *[]any:
		array, ok := value.([]any)
		if !ok {
			return errors.New("array target required")
		}
		*pointer = array
		return nil
	case *any:
		*pointer = value
		return nil
	default:
		return errors.New("unsupported target")
	}
}
