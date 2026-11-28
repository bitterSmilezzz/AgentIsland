package capabilities

import (
	"errors"
	"strconv"
	"strings"
)

type valueSpan struct{ start, end int }

// IsArrayOfTables distinguishes a section declared with double-bracket
// headers from a scalar array containing inline tables.
func (v *tomlValue) IsArrayOfTables() bool { return v != nil && v.arrayOfTables }

// ReplaceBool changes only the value token recorded by ParseTOML. Pass the
// same text that produced v. The key, indentation, and comments are preserved.
func (v *tomlValue) ReplaceBool(text string, value bool) (string, error) {
	if _, ok := v.AsBool(); !ok || v.span == nil || v.span.end > len(text) || text[v.span.start:v.span.end] != v.raw {
		return "", errors.New("TOML boolean location cannot be verified")
	}
	return text[:v.span.start] + strconv.FormatBool(value) + text[v.span.end:], nil
}

// AppendTable separates a new table from the previous line, retaining the
// original trailing whitespace. The caller supplies a complete table.
func AppendTable(text, table string) string {
	if text == "" {
		return table
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text + "\n" + table
}
