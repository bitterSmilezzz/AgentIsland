package capabilities

import (
	"strings"
	"testing"
)

// Editing a value must not disturb the line it sits on: the guard verifies the
// recorded span still holds the text that was parsed. A caller that hands over
// changed text must be refused instead of getting a scrambled document.
func TestReplaceBoolRefusesTextThatMovedUnderTheSpan(t *testing.T) {
	document := "# keep me\nname = \"agentisland\"\nenabled = true\n"
	table, err := ParseTOML(document)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	value := table.Get("enabled")
	if value == nil {
		t.Fatal("enabled not parsed")
	}
	edited, err := value.ReplaceBool(document, false)
	if err != nil {
		t.Fatalf("replace: %v", err)
	}
	if !strings.Contains(edited, "enabled = false") {
		t.Fatalf("value not replaced: %q", edited)
	}
	if !strings.Contains(edited, "# keep me") || !strings.Contains(edited, `name = "agentisland"`) {
		t.Fatalf("untouched lines must survive: %q", edited)
	}

	// The same span against text that grew in front of it: the recorded text no
	// longer sits at those offsets, so writing there would corrupt a key.
	shifted := "# a longer comment line\n" + document
	if _, err := value.ReplaceBool(shifted, false); err == nil {
		t.Fatal("a span that no longer matches its text must be refused")
	}

	// A non-boolean value is never rewritten as a boolean.
	stringDoc := `note = "true"`
	other, err := ParseTOML(stringDoc)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, err := other.Get("note").ReplaceBool(stringDoc, true); err == nil {
		t.Fatal("a string must not be replaced as a boolean")
	}
}

// Appending a table must keep the new table separated from the previous line,
// even when the original text did not end with a newline.
func TestAppendTableKeepsASeparation(t *testing.T) {
	table := "[mcp_servers.new]\ncommand = \"x\""
	cases := []struct {
		name string
		text string
		want string
	}{
		{"empty document", "", table},
		{"already newline terminated", "a = 1\n", "a = 1\n\n" + table},
		{"no trailing newline", "a = 1", "a = 1\n\n" + table},
	}
	for _, tc := range cases {
		if got := AppendTable(tc.text, table); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
	// Two appends must not run together: the parser would read one table.
	once := AppendTable("a = 1", table)
	twice := AppendTable(once, table)
	if !strings.Contains(twice, table+"\n\n"+table) {
		t.Fatalf("appended tables ran together: %q", twice)
	}
}

// The root table has no header to edit; asking for it is a caller bug, and
// answering with an empty document would silently discard the whole file.
func TestEditTableRefusesTheRootPath(t *testing.T) {
	document := "a = 1\n"
	table, err := ParseTOML(document)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, err := table.EditTable(document, nil, []Field{{Key: "a", Value: "2"}}, nil); err == nil {
		t.Fatal("an empty path must be refused")
	}
	if _, err := table.EditTable(document, []string{}, nil, nil); err == nil {
		t.Fatal("an empty path must be refused for removal too")
	}
}

// Removing a table that is not there is refused by name rather than reported
// as a successful edit.
func TestEditTableRefusesAMissingTable(t *testing.T) {
	document := "[present]\na = 1\n"
	table, err := ParseTOML(document)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, err := table.EditTable(document, []string{"absent"}, nil, nil); err == nil {
		t.Fatal("removing a missing table must be refused")
	}
	// Creating it, on the other hand, is the documented path.
	created, err := table.EditTable(document, []string{"absent"}, []Field{{Key: "b", Value: "2"}}, nil)
	if err != nil {
		t.Fatalf("creating a table: %v", err)
	}
	if !strings.Contains(created, "[absent]") || !strings.Contains(created, "b = 2") {
		t.Fatalf("new table not written: %q", created)
	}
	if !strings.Contains(created, "a = 1") {
		t.Fatalf("the existing table must survive: %q", created)
	}
}
