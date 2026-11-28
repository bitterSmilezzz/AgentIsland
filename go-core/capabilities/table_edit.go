package capabilities

import (
	"cmp"
	"errors"
	"slices"
	"strconv"
	"strings"
)

// Field is a TOML key and an already encoded value to set in a table.
type Field struct{ Key, Value string }

type replacement struct {
	valueSpan
	text string
}

// EditTable edits the named table using the spans from the same parsed text.
// Transport changes can drop fields before inserting their replacements. A
// nil set and nil remove delete the named table, including its subtables.
func (root *tomlTable) EditTable(text string, path []string, set []Field, remove []string) (string, error) {
	if len(path) == 0 {
		return "", errors.New("cannot edit the root TOML table")
	}
	parentPath := path[:len(path)-1]
	parentScope, parentPrefix, parent := tableScope(root, parentPath)
	name := path[len(path)-1]
	target := parent.Get(name).Table()
	prefix := append(slices.Clone(parentPrefix), name)

	if set == nil && remove == nil {
		if target == nil {
			return "", errors.New("TOML table to remove does not exist")
		}
		if parentScope.inline != nil {
			return applyEdits(text, []replacement{editInline(text, parentScope, false, prefix, nil, nil, nil, true)})
		}
		var edits []replacement
		for _, field := range parentScope.assignments {
			if startsWith(field.key, prefix) {
				edits = append(edits, replacement{valueSpan: lineSpan(text, field.span.start, field.span.end)})
			}
		}
		if target.inline == nil {
			walkTableLines(text, target, func(span valueSpan) { edits = append(edits, replacement{valueSpan: span}) })
		}
		return applyEdits(text, edits)
	}

	if target == nil {
		if parentScope.inline != nil {
			return applyEdits(text, []replacement{editInline(text, parentScope, true, parentPrefix, []string{name}, set, nil, false)})
		}
		return addTable(text, path, parent, parentScope, set, createdAncestors(root, parentPath, parentScope)), nil
	}

	scope, prefix, _ := tableScope(root, path)
	if scope.inline != nil {
		return applyEdits(text, []replacement{editInline(text, scope, false, prefix, nil, set, remove, false)})
	}
	return editBlock(text, target, scope, prefix, set, remove)
}

// EditRootFields sets top-level scalar assignments, replacing only the value
// token of a key that already exists and appending new keys after the last
// root-level assignment. Untouched keys keep their text and comments.
func (t *tomlTable) EditRootFields(text string, set []Field) (string, error) {
	var edits []replacement
	insert := 0
	for _, field := range t.assignments {
		line := lineSpan(text, field.span.start, field.span.end)
		insert = max(insert, line.end)
		if len(field.key) != 1 {
			continue
		}
		for _, change := range set {
			if field.key[0] == change.Key && field.value != nil && field.value.span != nil {
				edits = append(edits, replacement{valueSpan: *field.value.span, text: change.Value})
			}
		}
	}
	existing := make(map[string]bool, len(edits))
	for _, change := range set {
		for _, field := range t.assignments {
			if len(field.key) == 1 && field.key[0] == change.Key && field.value != nil && field.value.span != nil {
				existing[change.Key] = true
			}
		}
	}
	newline := lineEnding(text, insert)
	var added strings.Builder
	for _, change := range set {
		if !existing[change.Key] {
			added.WriteString(TOMLKey(change.Key) + " = " + change.Value + newline)
		}
	}
	if added.Len() > 0 {
		insertText := added.String()
		if insert > 0 && text[insert-1] != '\n' {
			insertText = newline + insertText
		}
		edits = append(edits, replacement{valueSpan: valueSpan{start: insert, end: insert}, text: insertText})
	}
	return applyEdits(text, edits)
}

// tableScope finds the enclosing syntactic table and the dotted key path
// relative to it. The logical target may be implicit in dotted assignments.
func tableScope(root *tomlTable, path []string) (scope *tomlTable, prefix []string, target *tomlTable) {
	scope, target = root, root
	for i, key := range path {
		target = target.Get(key).Table()
		if target == nil {
			return scope, append(prefix, path[i:]...), nil
		}
		if target.inline != nil || target.header != nil {
			scope, prefix = target, nil
		} else {
			prefix = append(prefix, key)
		}
	}
	return scope, prefix, target
}

func startsWith(key, prefix []string) bool {
	return len(key) >= len(prefix) && slices.Equal(key[:len(prefix)], prefix)
}

func lineSpan(text string, start, end int) valueSpan {
	start = strings.LastIndexByte(text[:start], '\n') + 1
	if next := strings.IndexByte(text[end:], '\n'); next >= 0 {
		end += next + 1
	} else {
		end = len(text)
	}
	return valueSpan{start: start, end: end}
}

func walkTableLines(text string, table *tomlTable, visit func(valueSpan)) {
	if table == nil || table.inline != nil {
		return
	}
	if table.header != nil {
		visit(*table.header)
	}
	for _, field := range table.assignments {
		visit(lineSpan(text, field.span.start, field.span.end))
	}
	for _, key := range table.order {
		child := table.Get(key)
		if child.arrayOfTables {
			for _, entry := range child.array {
				walkTableLines(text, entry.table, visit)
			}
		} else {
			walkTableLines(text, child.table, visit)
		}
	}
}

// createdAncestors lists the header paths this edit would have to create
// because the table did not exist at all. Rust renders every table it inserts
// as an explicit header, including empty parents.
func createdAncestors(root *tomlTable, parentPath []string, _ *tomlTable) []string {
	var headers []string
	walk := root
	for i, segment := range parentPath {
		value := walk.Get(segment)
		if value == nil || value.Table() == nil {
			headers = append(headers, keyPath(parentPath[:i+1]))
			break
		}
		walk = value.Table()
	}
	return headers
}

func addTable(text string, path []string, parent, scope *tomlTable, set []Field, ancestors []string) string {
	end := 0
	for _, field := range scope.assignments {
		end = max(end, lineSpan(text, field.span.start, field.span.end).end)
	}
	walkTableLines(text, parent, func(span valueSpan) { end = max(end, span.end) })
	if end == 0 {
		end = len(text)
	}
	newline := lineEnding(text, end)
	var block strings.Builder
	for _, ancestor := range ancestors {
		block.WriteString("[" + ancestor + "]" + newline + newline)
	}
	block.WriteString("[" + keyPath(path) + "]" + newline)
	for _, field := range set {
		block.WriteString(TOMLKey(field.Key) + " = " + field.Value + newline)
	}
	// Place a new header after its sibling server tables and their values.
	// Use existing separators when they are present.
	for strings.HasPrefix(text[end:], newline) {
		end += len(newline)
	}
	prefix := text[:end]
	if prefix != "" && !strings.HasSuffix(prefix, newline+newline) {
		if !strings.HasSuffix(prefix, newline) {
			prefix += newline
		}
		prefix += newline
	}
	if end < len(text) {
		block.WriteString(newline)
	}
	return prefix + block.String() + text[end:]
}

func editBlock(text string, target, scope *tomlTable, prefix []string, set []Field, remove []string) (string, error) {
	var edits []replacement
	end := 0
	if scope.header != nil {
		end = scope.header.end
	}
	for _, field := range scope.assignments {
		if !startsWith(field.key, prefix) || len(field.key) == len(prefix) {
			continue
		}
		line := lineSpan(text, field.span.start, field.span.end)
		end = max(end, line.end)
		if slices.Contains(remove, field.key[len(prefix)]) {
			edits = append(edits, replacement{valueSpan: line})
		}
	}
	for _, key := range remove {
		walkTableLines(text, target.Get(key).Table(), func(span valueSpan) { edits = append(edits, replacement{valueSpan: span}) })
		if value := target.Get(key); value.IsArrayOfTables() {
			for _, entry := range value.Array() {
				walkTableLines(text, entry.Table(), func(span valueSpan) { edits = append(edits, replacement{valueSpan: span}) })
			}
		}
	}
	if end == 0 {
		return "", errors.New("cannot locate TOML table body")
	}
	newline := lineEnding(text, end)
	var added strings.Builder
	for _, field := range set {
		if existing := target.Get(field.Key); existing != nil && existing.span != nil && !slices.Contains(remove, field.Key) {
			edits = append(edits, replacement{valueSpan: *existing.span, text: field.Value})
			continue
		}
		added.WriteString(keyPath(append(slices.Clone(prefix), field.Key)) + " = " + field.Value + newline)
	}
	if added.Len() > 0 {
		insert := added.String()
		if end > 0 && text[end-1] != '\n' {
			// A deleted final assignment already removes its unterminated line.
			if !slices.ContainsFunc(edits, func(edit replacement) bool { return edit.end == end && edit.text == "" }) {
				insert = newline + insert
			}
		}
		edits = append(edits, replacement{valueSpan: valueSpan{start: end, end: end}, text: insert})
	}
	return applyEdits(text, edits)
}

func editInline(text string, scope *tomlTable, insertInline bool, prefix, entry []string, set []Field, remove []string, deleteTable bool) replacement {
	span := *scope.inline
	innerEnd := span.end - 1
	previous := span.start + 1
	parts := make([]string, 0, len(scope.assignments)+len(set))
	updated := make(map[string]bool, len(set))
	skipped := make(map[int]bool)
	for i, field := range scope.assignments {
		if len(field.key) >= 2 && slices.Equal(field.key[:2], prefix) {
			skipped[i+1] = true
		}
	}
	for i, field := range scope.assignments {
		boundary := innerEnd
		if i+1 < len(scope.assignments) {
			boundary = scope.assignments[i+1].span.start
		}
		separator := inlineComma(text[field.span.end:boundary])
		end := boundary
		if separator >= 0 {
			end = field.span.end + separator
		}
		start := previous
		piece := text[start:end]
		previous = end + 1
		if skipped[i+1] {
			continue
		}
		if startsWith(field.key, prefix) {
			if deleteTable || len(field.key) > len(prefix) && slices.Contains(remove, field.key[len(prefix)]) {
				continue
			}
			for _, change := range set {
				if len(field.key) == len(prefix)+1 && field.key[len(prefix)] == change.Key {
					piece = text[start:field.value.span.start] + change.Value + text[field.span.end:end]
					updated[change.Key] = true
					break
				}
			}
		}
		parts = append(parts, piece)
	}
	if !insertInline {
		for _, field := range set {
			if !updated[field.Key] {
				parts = append(parts, " "+keyPath(append(slices.Clone(prefix), field.Key))+" = "+field.Value)
			}
		}
	}
	if insertInline {
		fields := make([]string, 0, len(set))
		for _, field := range set {
			fields = append(fields, TOMLKey(field.Key)+" = "+field.Value)
		}
		parts = append(parts, " "+keyPath(entry)+" = { "+strings.Join(fields, ", ")+" }")
	}
	if len(parts) == 0 {
		return replacement{valueSpan: span, text: "{}"}
	}
	return replacement{valueSpan: span, text: "{" + strings.TrimRight(strings.Join(parts, ","), " 	") + " }"}
}

func inlineComma(gap string) int {
	comment := false
	for i, c := range gap {
		switch c {
		case '#':
			comment = true
		case '\n':
			comment = false
		case ',':
			if !comment {
				return i
			}
		}
	}
	return -1
}

func applyEdits(text string, edits []replacement) (string, error) {
	slices.SortFunc(edits, func(a, b replacement) int {
		if a.start == b.start {
			return cmp.Compare(a.end, b.end)
		}
		return cmp.Compare(a.start, b.start)
	})
	var out strings.Builder
	previous := 0
	for _, edit := range edits {
		if edit.start < previous || edit.end < edit.start || edit.end > len(text) {
			return "", errors.New("overlapping or invalid TOML edits")
		}
		out.WriteString(text[previous:edit.start])
		out.WriteString(edit.text)
		previous = edit.end
	}
	out.WriteString(text[previous:])
	return out.String(), nil
}

func lineEnding(text string, end int) string {
	if strings.HasSuffix(text[:end], "\r\n") {
		return "\r\n"
	}
	return "\n"
}

func keyPath(keys []string) string {
	parts := make([]string, len(keys))
	for i, key := range keys {
		parts[i] = TOMLKey(key)
	}
	return strings.Join(parts, ".")
}

func TOMLKey(key string) string {
	if key != "" && !strings.ContainsFunc(key, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_')
	}) {
		return key
	}
	return strconv.Quote(key)
}
