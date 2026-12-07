package capabilities

import (
	"strings"
	"testing"
)

// Root fields are the ones a provider profile writes back: an existing key must
// get a new value in place, a new key must be appended, and untouched keys —
// including their comments — must survive.
func TestEditRootFieldsReplacesInPlaceAndAppendsNewKeys(t *testing.T) {
	document := "# leading comment\nmodel = \"old-model\"\nmodel_provider = \"openai\"\n\n[mcp_servers.x]\ncommand = \"c\"\n"
	table, err := ParseTOML(document)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	edited, err := table.EditRootFields(document, []Field{
		{Key: "model", Value: "\"new-model\""},
		{Key: "wire_api", Value: "\"responses\""},
	})
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	if !strings.Contains(edited, "model = \"new-model\"") {
		t.Fatalf("existing key not replaced in place: %q", edited)
	}
	if strings.Count(edited, "model = ") != 1 {
		t.Fatalf("an existing key must not be appended twice: %q", edited)
	}
	if !strings.Contains(edited, "model_provider = \"openai\"") {
		t.Fatalf("an unmentioned key must survive: %q", edited)
	}
	if !strings.Contains(edited, "# leading comment") {
		t.Fatalf("a comment must survive: %q", edited)
	}
	if !strings.Contains(edited, "wire_api = \"responses\"") {
		t.Fatalf("a new root key must be appended: %q", edited)
	}
	if !strings.Contains(edited, "[mcp_servers.x]") {
		t.Fatalf("tables must survive: %q", edited)
	}
	// The appended key must land among the root assignments, not after a table
	// header — otherwise it would silently belong to that table.
	rootEnd := strings.Index(edited, "[mcp_servers.x]")
	if wire := strings.Index(edited, "wire_api"); wire == -1 || wire > rootEnd {
		t.Fatalf("a new root key must be written before the first table header: %q", edited)
	}
}

// Re-applying the same values is a no-op: it must not duplicate keys and must
// not move a key it already found.
func TestEditRootFieldsIsIdempotent(t *testing.T) {
	document := "model = \"m\"\n"
	table, err := ParseTOML(document)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	once, err := table.EditRootFields(document, []Field{{Key: "model", Value: "\"m2\""}})
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	again, err := table.EditRootFields(once, []Field{{Key: "model", Value: "\"m2\""}})
	if err != nil {
		t.Fatalf("second edit: %v", err)
	}
	if strings.Count(again, "model = ") != 1 {
		t.Fatalf("a repeated edit duplicated the key: %q", again)
	}
}

// A section declared with double-bracket headers is an array of tables; a scalar
// array that happens to contain inline tables is not. Callers branch on this,
// so the two must not collapse.
func TestIsArrayOfTablesSeparatesTheTwoShapes(t *testing.T) {
	document := "[[server]]\ncommand = \"a\"\n\n[[server]]\ncommand = \"b\"\n"
	table, err := ParseTOML(document)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	value := table.Get("server")
	if value == nil || !value.IsArrayOfTables() {
		t.Fatalf("double-bracket headers must be an array of tables: %+v", value)
	}

	inline := "server = [{ command = \"a\" }]\n"
	scalar, err := ParseTOML(inline)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	scalarValue := scalar.Get("server")
	if scalarValue == nil {
		t.Fatal("the scalar array must be parsed")
	}
	if scalarValue.IsArrayOfTables() {
		t.Fatal("a scalar array is not an array of tables")
	}
	if (*tomlValue)(nil).IsArrayOfTables() {
		t.Fatal("a nil value is not an array of tables")
	}
}
