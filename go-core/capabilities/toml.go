package capabilities

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

var errNotATable = errors.New("mcp_servers is not a table")

type mcpServer struct {
	Name     string
	Valid    bool
	Disabled bool
}

// Value and Table retain document order and the source locations of parsed values.
type Value = tomlValue
type Table = tomlTable

type tomlValue struct {
	kind          unstable.Kind
	data          string
	table         *tomlTable
	array         []*tomlValue
	arrayOfTables bool
	raw           string
	span          *valueSpan
}

type tomlTable struct {
	order       []string
	keys        map[string]*tomlValue
	header      *valueSpan
	inline      *valueSpan
	assignments []assignment
}

type assignment struct {
	key   []string
	span  valueSpan
	value *tomlValue
}

func newTable() *tomlTable { return &tomlTable{keys: map[string]*tomlValue{}} }

func (t *tomlTable) set(key string, value *tomlValue) {
	if _, exists := t.keys[key]; !exists {
		t.order = append(t.order, key)
	}
	t.keys[key] = value
}

func parseMCPServers(document string) ([]mcpServer, error) {
	root, err := ParseTOML(document)
	if err != nil {
		return nil, err
	}
	value := root.Get("mcp_servers")
	if value == nil {
		return []mcpServer{}, nil
	}
	if value.Table() == nil {
		return nil, errNotATable
	}
	servers := []mcpServer{}
	for _, name := range value.Table().Keys() {
		entry := value.Table().Get(name).Table()
		if entry == nil {
			continue
		}
		command, _ := entry.Get("command").AsString()
		url, _ := entry.Get("url").AsString()
		enabled, boolean := entry.Get("enabled").AsBool()
		servers = append(servers, mcpServer{
			Name: name, Valid: strings.TrimSpace(command) != "" || strings.TrimSpace(url) != "",
			Disabled: boolean && !enabled,
		})
	}
	return servers, nil
}

// ParseTOML validates the document, then builds an ordered view from the
// tokenizer. Validation covers collisions between dotted keys and tables.
func ParseTOML(document string) (*Table, error) {
	data := []byte(document)
	var decoded map[string]any
	if err := toml.Unmarshal(data, &decoded); err != nil {
		return nil, err
	}
	root := newTable()
	current := root
	var parser unstable.Parser
	parser.Reset(data)
	for parser.NextExpression() {
		node := parser.Expression()
		switch node.Kind {
		case unstable.Table, unstable.ArrayTable:
			keys, _, first := keyParts(node)
			parent := ensurePath(root, keys[:len(keys)-1])
			key := keys[len(keys)-1]
			if node.Kind == unstable.ArrayTable {
				value := parent.Get(key)
				if value == nil {
					value = &tomlValue{arrayOfTables: true}
					parent.set(key, value)
				}
				current = newTable()
				value.array = append(value.array, &tomlValue{table: current})
			} else {
				current = ensurePath(parent, keys[len(keys)-1:])
			}
			span := lineSpan(document, first, first)
			current.header = &span
		case unstable.KeyValue:
			addAssignment(current, node, document)
		}
	}
	if err := parser.Error(); err != nil {
		return nil, err
	}
	return root, nil
}

func ensurePath(table *tomlTable, path []string) *tomlTable {
	for _, key := range path {
		value := table.Get(key)
		if value == nil {
			value = &tomlValue{table: newTable()}
			table.set(key, value)
		}
		if value.arrayOfTables {
			value = value.array[len(value.array)-1]
		}
		table = value.table
	}
	return table
}

func keyParts(node *unstable.Node) (parts []string, end, start int) {
	for iter := node.Key(); iter.Next(); {
		key := iter.Node()
		if len(parts) == 0 {
			start = int(key.Raw.Offset)
		}
		parts = append(parts, string(key.Data))
		end = int(key.Raw.Offset + key.Raw.Length)
	}
	return parts, end, start
}

func addAssignment(scope *tomlTable, node *unstable.Node, document string) {
	key, keyEnd, _ := keyParts(node)
	span := valueSpan{start: int(node.Raw.Offset), end: int(node.Raw.Offset + node.Raw.Length)}
	_, after, _ := strings.Cut(document[keyEnd:span.end], "=")
	valueText := strings.TrimLeft(after, " \t")
	valueSpan := valueSpan{start: span.end - len(valueText), end: span.end}
	value := parseNode(node.Value(), document, &valueSpan)
	parent := ensurePath(scope, key[:len(key)-1])
	parent.set(key[len(key)-1], value)
	scope.assignments = append(scope.assignments, assignment{key: key, span: span, value: value})
}

func parseNode(node *unstable.Node, document string, span *valueSpan) *tomlValue {
	value := &tomlValue{kind: node.Kind, data: string(node.Data), span: span}
	if span != nil {
		value.raw = document[span.start:span.end]
	} else if node.Raw.Length != 0 {
		value.raw = document[node.Raw.Offset : node.Raw.Offset+node.Raw.Length]
	}
	switch node.Kind {
	case unstable.InlineTable:
		value.table = newTable()
		value.table.inline = span
		for iter := node.Children(); iter.Next(); {
			addAssignment(value.table, iter.Node(), document)
		}
	case unstable.Array:
		value.array = []*tomlValue{}
		for iter := node.Children(); iter.Next(); {
			value.array = append(value.array, parseNode(iter.Node(), document, nil))
		}
	}
	return value
}

func (t *tomlTable) Get(key string) *tomlValue {
	if t == nil {
		return nil
	}
	return t.keys[key]
}

func (t *tomlTable) Keys() []string {
	if t == nil {
		return nil
	}
	return slices.Clone(t.order)
}

func (v *tomlValue) IsTable() bool { return v.Table() != nil }

func (v *tomlValue) AsString() (string, bool) {
	if v == nil || v.kind != unstable.String {
		return "", false
	}
	return v.data, true
}

func (v *tomlValue) AsBool() (bool, bool) {
	if v == nil || v.kind != unstable.Bool {
		return false, false
	}
	return v.raw == "true", true
}

func (v *tomlValue) Table() *tomlTable {
	if v == nil {
		return nil
	}
	return v.table
}

func (v *tomlValue) Array() []*tomlValue {
	if v == nil {
		return nil
	}
	return v.array
}

func (v *tomlValue) StringArray() ([]string, bool) {
	if v == nil || v.kind != unstable.Array {
		return nil, false
	}
	result := make([]string, 0, len(v.array))
	for _, element := range v.array {
		text, ok := element.AsString()
		if !ok {
			return nil, false
		}
		result = append(result, text)
	}
	return result, true
}

func (v *tomlValue) Raw() string {
	if v == nil {
		return ""
	}
	return v.raw
}

// CanonicalString compares keys and parsed values independent of comments,
// indentation, quoting of string values and table representation.
func (t *tomlTable) CanonicalString() string {
	var out strings.Builder
	keys := t.Keys()
	slices.Sort(keys)
	for _, key := range keys {
		out.WriteString(strconv.Quote(key))
		out.WriteByte('=')
		out.WriteString(t.Get(key).CanonicalString())
		out.WriteByte('\n')
	}
	return out.String()
}

func (v *tomlValue) CanonicalString() string {
	if v == nil {
		return ""
	}
	if v.table != nil {
		return "{" + v.table.CanonicalString() + "}"
	}
	if v.array != nil {
		parts := make([]string, len(v.array))
		for i, child := range v.array {
			parts[i] = child.CanonicalString()
		}
		return "[" + strings.Join(parts, ",") + "]"
	}
	if value, ok := v.AsString(); ok {
		return strconv.Quote(value)
	}
	return v.raw
}
