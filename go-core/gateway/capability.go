package gateway

import "sort"

// EntryCapability is one thing an operator can do with the gateway, and the CLI
// subcommand that does it.
//
// The matrix exists because "the docs say there is a command" and "the binary
// dispatches that command" are different facts that drift apart silently. It is
// data rather than prose so a gate can check it in both directions: a claimed
// subcommand must exist, and an implemented subcommand must be claimed.
//
// The GUI and web columns are deliberately absent. Declaring a column nothing
// checks would put unchecked claims next to checked ones in the same table,
// which is how a matrix stops being evidence.
type EntryCapability struct {
	// Name is the operator-facing ability, in the words a person would use.
	Name string
	// Command is the gateway subcommand that performs it, e.g. "bill".
	Command string
	// Page is the workbench page key that shows the same readings, empty when
	// the GUI has no equivalent.
	//
	// It is a claim about another table, so it is checked against that table
	// (app/ui/js/navigation.js workbenchPages) rather than trusted.
	Page string
	// Reads and Writes say whether the subcommand touches state: a reader is
	// safe to run while the service is up, a writer is not.
	Reads  bool
	Writes bool
}

// GatewayCapabilities is the declared matrix: one row per gateway subcommand.
//
// Every row is a subcommand the binary dispatches. A capability that has no
// subcommand is not listed, because listing it would claim an entry that does
// not exist.
func GatewayCapabilities() []EntryCapability {
	return []EntryCapability{
		{Name: "serve the loopback gateway", Command: "serve", Page: "overview", Writes: true},
		{Name: "bill the ledger", Command: "bill", Page: "tokenAnalytics", Reads: true},
		{Name: "aggregate ledger statistics", Command: "stats", Page: "tokenAnalytics", Reads: true},
		{Name: "validate or publish the config", Command: "config", Page: "settings", Reads: true, Writes: true},
		{Name: "export request readings over OTLP", Command: "export", Page: "settings", Reads: true, Writes: true},
		{Name: "report cache savings", Command: "cache", Page: "tokenAnalytics", Reads: true},
		{Name: "evaluate alert thresholds", Command: "alert", Page: "remote", Reads: true},
	}
}

// EntryCapabilityCommands returns the declared subcommands, sorted.
func EntryCapabilityCommands() []string {
	rows := GatewayCapabilities()
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Command)
	}
	sort.Strings(out)
	return out
}

// EntryCapabilityRefusal reports a matrix row that could not be checked.
type EntryCapabilityRefusal struct {
	Code string
	Name string
}

const (
	CapabilityEmptyName   = "capability_empty_name"
	CapabilityEmptyCmd    = "capability_empty_command"
	CapabilityDuplicate   = "capability_duplicate_command"
	CapabilityNoOperation = "capability_declares_no_operation"
)

func (e *EntryCapabilityRefusal) Error() string {
	if e.Name == "" {
		return e.Code
	}
	return e.Code + ": " + e.Name
}

// ValidateCapabilities checks the matrix itself, before it is compared with the
// binary. A row that names nothing cannot be checked against anything, and a
// duplicate row would let one subcommand be covered twice while another is
// missed.
func ValidateEntryCapabilities(rows []EntryCapability) error {
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		if row.Name == "" {
			return &EntryCapabilityRefusal{Code: CapabilityEmptyName}
		}
		if row.Command == "" {
			return &EntryCapabilityRefusal{Code: CapabilityEmptyCmd, Name: row.Name}
		}
		if seen[row.Command] {
			return &EntryCapabilityRefusal{Code: CapabilityDuplicate, Name: row.Command}
		}
		seen[row.Command] = true
		if !row.Reads && !row.Writes {
			return &EntryCapabilityRefusal{Code: CapabilityNoOperation, Name: row.Name}
		}
	}
	return nil
}
