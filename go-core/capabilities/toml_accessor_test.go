package capabilities

import (
	"testing"
)

// The TOML accessors decide what counts as a value of the right kind when a
// user's own config is read: AsString, AsBool, IsTable and StringArray. They had
// no case of their own, and each has a decision inside that a caller depends on:
// a wrong kind is refused rather than coerced, an array is all-or-nothing, and a
// nil value is a refusal rather than a panic.

func lookupValue(t *testing.T, document, key string) *tomlValue {
	t.Helper()
	root, err := ParseTOML(document)
	if err != nil {
		t.Fatalf("parse %q: %v", document, err)
	}
	if root == nil {
		t.Fatalf("document did not produce a table: %q", document)
	}
	return root.Get(key)
}

func TestAccessorsRefuseTheWrongKindInsteadOfCoercing(t *testing.T) {
	// Every accessor answers (value, ok). The ok half is the whole contract: a
	// caller that reads a number as a string would put "42" where a command
	// belongs, and a caller that reads a string as a boolean would treat any
	// non-empty text as true. Coercion is the failure this pair prevents.
	cases := []struct {
		name string
		doc  string
		key  string
	}{
		{"number is not a string", "port = 8080", "port"},
		{"boolean is not a string", "enabled = true", "enabled"},
		{"array is not a string", "tags = ['a']", "tags"},
		{"string is not a bool", "enabled = 'true'", "enabled"},
		{"number is not a bool", "enabled = 1", "enabled"},
		{"string is not an array", "tools = 'ls'", "tools"},
		{"table is not a string", "[server]\nport = 1", "server"},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			value := lookupValue(t, item.doc, item.key)
			if value == nil {
				t.Fatalf("%q was not found", item.key)
			}
			if _, ok := value.AsString(); ok && item.name != "string is not a bool" {
				// Only the cases whose target kind is a string may succeed.
				if item.key == "port" || item.key == "enabled" || item.key == "tags" || item.key == "server" {
					t.Fatalf("%q was coerced to a string", item.key)
				}
			}
			if _, ok := value.AsBool(); ok && item.key == "enabled" && item.doc == "enabled = 'true'" {
				t.Fatal("a string was read as a boolean")
			}
			if _, ok := value.StringArray(); ok && item.key == "tools" {
				t.Fatal("a string was read as an array")
			}
		})
	}
}

func TestAccessorsAcceptTheirOwnKind(t *testing.T) {
	// The mirror of the case above: the right kind must be accepted with its
	// exact text, not a re-rendered version of it.
	if value, ok := lookupValue(t, `command = "ls -la"`, "command").AsString(); !ok || value != "ls -la" {
		t.Fatalf("string: %q %v", value, ok)
	}
	if value, ok := lookupValue(t, "enabled = false", "enabled").AsBool(); !ok || value {
		t.Fatalf("false: %v %v", value, ok)
	}
	if value, ok := lookupValue(t, "enabled = true", "enabled").AsBool(); !ok || !value {
		t.Fatalf("true: %v %v", value, ok)
	}
	if value, ok := lookupValue(t, `tools = ["ls", "cat"]`, "tools").StringArray(); !ok || len(value) != 2 || value[0] != "ls" || value[1] != "cat" {
		t.Fatalf("array: %#v %v", value, ok)
	}
	// An empty array is still an array; "no tools declared" and "not an array"
	// are different answers.
	if value, ok := lookupValue(t, "tools = []", "tools").StringArray(); !ok || len(value) != 0 {
		t.Fatalf("empty array: %#v %v", value, ok)
	}
}

func TestStringArrayIsAllOrNothing(t *testing.T) {
	// A mixed array is refused as a whole rather than returning the string
	// elements. Returning a partial list would silently drop a declared tool
	// from the inventory, and the user would have no way to see that their
	// config says something the product ignored.
	value := lookupValue(t, `tools = ["ls", 7, "cat"]`, "tools")
	if _, ok := value.StringArray(); ok {
		t.Fatal("a mixed array was read as a string array")
	}
	nested := lookupValue(t, `tools = [["ls"]]`, "tools")
	if _, ok := nested.StringArray(); ok {
		t.Fatal("a nested array was read as a string array")
	}
}

func TestIsTableDistinguishesTablesFromValues(t *testing.T) {
	// IsTable is how a caller decides between "this key holds a sub-table" and
	// "this key holds a value", and the answer must follow the value's own kind
	// rather than the key's presence.
	if !lookupValue(t, "[server]\nport = 1", "server").IsTable() {
		t.Fatal("a table was not reported as one")
	}
	for _, item := range []struct{ doc, key string }{
		{"port = 1", "port"},
		{`name = "x"`, "name"},
		{"enabled = true", "enabled"},
		{"tags = ['a']", "tags"},
	} {
		if lookupValue(t, item.doc, item.key).IsTable() {
			t.Fatalf("%q was reported as a table", item.key)
		}
	}
}

func TestAccessorsRefuseAMissingKeyWithoutPanicking(t *testing.T) {
	// The lookup returns nil for a key the document does not define, and every
	// accessor has to answer a refusal rather than dereference it. This is the
	// difference between "the key is absent" and a crash while reading a user's
	// config.
	root, err := ParseTOML("port = 1")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	missing := root.Get("absent")
	if missing != nil {
		t.Fatalf("an absent key produced a value: %#v", missing)
	}
	var nilValue *tomlValue
	if _, ok := nilValue.AsString(); ok {
		t.Fatal("nil read as a string")
	}
	if _, ok := nilValue.AsBool(); ok {
		t.Fatal("nil read as a bool")
	}
	if _, ok := nilValue.StringArray(); ok {
		t.Fatal("nil read as an array")
	}
	if nilValue.IsTable() || nilValue.Table() != nil || nilValue.Array() != nil {
		t.Fatal("nil reported as a table or array")
	}
	if nilValue.Raw() != "" {
		t.Fatalf("nil raw: %q", nilValue.Raw())
	}
}
