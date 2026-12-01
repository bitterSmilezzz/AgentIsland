package gateway

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// dispatchSource reads the CLI dispatcher. The matrix is a claim about the
// binary, so the binary has to be the other side of the comparison: a table
// checked only against itself proves nothing.
func dispatchSource(t *testing.T) string {
	t.Helper()
	const path = "../cmd/agentisland-core/main.go"
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the dispatcher must be readable: %v", err)
	}
	return string(raw)
}

// dispatchedSubcommands extracts the gateway subcommands the binary actually
// routes. Matching on the argument comparison keeps this honest: a subcommand
// named only in a comment is not dispatched.
func dispatchedSubcommands(t *testing.T, source string) []string {
	t.Helper()
	pattern := regexp.MustCompile(`args\[1\] == "([a-z]+)"`)
	seen := map[string]bool{}
	for _, match := range pattern.FindAllStringSubmatch(source, -1) {
		seen[match[1]] = true
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	if len(out) == 0 {
		t.Fatal("no gateway subcommand found in the dispatcher; the pattern or the dispatcher moved")
	}
	return out
}

// TestCapabilityMatrixMatchesTheDispatcher is the gate: both directions.
//
// A claimed subcommand that the binary does not dispatch is documentation for a
// command nobody can run. A dispatched subcommand the matrix omits is an
// ability the table silently pretends does not exist. Either direction alone
// leaves half the drift invisible.
func TestCapabilityMatrixMatchesTheDispatcher(t *testing.T) {
	rows := GatewayCapabilities()
	if err := ValidateEntryCapabilities(rows); err != nil {
		t.Fatalf("the matrix is malformed: %v", err)
	}
	dispatched := dispatchedSubcommands(t, dispatchSource(t))
	have := map[string]bool{}
	for _, name := range dispatched {
		have[name] = true
	}
	claimed := map[string]bool{}
	for _, row := range rows {
		claimed[row.Command] = true
		if !have[row.Command] {
			t.Errorf("the matrix claims %q but the dispatcher does not route it", row.Command)
		}
	}
	for _, name := range dispatched {
		if !claimed[name] {
			t.Errorf("the dispatcher routes %q but no capability declares it", name)
		}
	}
}

// TestCapabilityCommandsAreSorted pins the accessor used by callers that need a
// stable list: an unsorted list makes a diff of the matrix look like a change.
func TestCapabilityCommandsAreSorted(t *testing.T) {
	got := EntryCapabilityCommands()
	want := append([]string{}, got...)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("commands must be sorted: %v", got)
	}
}

// TestCapabilityMatrixRefusals pins that a row which cannot be checked is
// refused at load rather than skipped: a row with no command would pass a
// comparison by matching nothing.
func TestCapabilityMatrixRefusals(t *testing.T) {
	cases := []struct {
		name string
		rows []EntryCapability
		code string
	}{
		{"no name", []EntryCapability{{Command: "bill", Reads: true}}, CapabilityEmptyName},
		{"no command", []EntryCapability{{Name: "x", Reads: true}}, CapabilityEmptyCmd},
		{"duplicate", []EntryCapability{
			{Name: "a", Command: "bill", Reads: true},
			{Name: "b", Command: "bill", Reads: true},
		}, CapabilityDuplicate},
		{"no operation", []EntryCapability{{Name: "a", Command: "bill"}}, CapabilityNoOperation},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := ValidateEntryCapabilities(c.rows)
			if err == nil {
				t.Fatalf("row must be refused: %+v", c.rows)
			}
			refusal, ok := err.(*EntryCapabilityRefusal)
			if !ok || refusal.Code != c.code {
				t.Fatalf("want %q, got %v", c.code, err)
			}
		})
	}
}

// TestCapabilityPagesExistInTheWorkbench pins the GUI column against the table
// that owns it.
//
// A matrix row can claim a page key that no longer exists after a rename. The
// claim is about app/ui/js/navigation.js workbenchPages, so that file is read
// here rather than restated: a restated list would drift exactly the same way.
//
// Direction one: every declared page must appear in the workbench. Direction two
// is deliberately not required — a page may exist without a gateway capability,
// which is what the overview page is.
func TestCapabilityPagesExistInTheWorkbench(t *testing.T) {
	// The test runs in its own package directory, so the repository root is two
	// levels up.
	source, err := os.ReadFile(filepath.Join("..", "..", "app", "ui", "js", "navigation.js"))
	if err != nil {
		t.Fatalf("the navigation table must be readable: %v", err)
	}
	declared := string(source)
	rows := GatewayCapabilities()
	claimed := 0
	for _, row := range rows {
		if row.Page == "" {
			continue
		}
		claimed++
		// The key appears as a quoted literal in the page list, so quoting it is
		// what keeps "tokenAnalytics" from matching a longer key that contains it.
		if !strings.Contains(declared, "['"+row.Page+"'") && !strings.Contains(declared, "\""+row.Page+"\"") {
			t.Errorf("%s claims page %q, which the workbench does not list", row.Name, row.Page)
		}
	}
	if claimed == 0 {
		t.Fatal("no row declares a page; the GUI column checks nothing")
	}
}
