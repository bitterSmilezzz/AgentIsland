package main

import "sort"

// EntryCapability is one ability the entry capability matrix claims for an
// entry of this binary, and the subcommand that provides it.
//
// The gateway keeps the same shape in go-core/gateway/capability.go. It exists
// because "the docs say there is a command" and "the binary dispatches that
// command" are different facts that drift apart silently; here the two sides
// are compared in both directions by TestDesktopEntryCapabilities.
type EntryCapability struct {
	// Entry is the interface the ability lives in: "tui" or "cli".
	Entry string
	// Name is the operator-facing ability, in the words a person would use.
	Name string
	// Command is the subcommand that performs it.
	Command string
}

// DesktopEntryCapabilities is the declared matrix for this binary's entries.
//
// A capability with no subcommand is not listed: listing it would claim an
// entry that does not exist.
func DesktopEntryCapabilities() []EntryCapability {
	rows := []EntryCapability{
		{Entry: "tui", Name: "持续观测看板", Command: "top"},
		{Entry: "cli", Name: "构建自检", Command: "selftest"},
		{Entry: "cli", Name: "打印版本", Command: "version"},
	}
	if checkAvailable {
		rows = append(rows, EntryCapability{Entry: "cli", Name: "只读排查孤儿进程", Command: "check"})
	}
	if cleanAvailable {
		rows = append(rows, EntryCapability{Entry: "cli", Name: "预览并终止异常进程", Command: "clean"})
	}
	return rows
}

// EntryCapabilityRefusal names one matrix row that could not be checked.
type EntryCapabilityRefusal struct {
	Code    string
	Subject string
}

func (e *EntryCapabilityRefusal) Error() string {
	if e.Subject == "" {
		return e.Code
	}
	return e.Code + ": " + e.Subject
}

const (
	CapabilityEmptyEntry   = "capability_empty_entry"
	CapabilityEmptyName    = "capability_empty_name"
	CapabilityEmptyCommand = "capability_empty_command"
	CapabilityUnknownEntry = "capability_unknown_entry"
	CapabilityDuplicate    = "capability_duplicate_command"
	CapabilityNotDispatch  = "capability_not_dispatched"
	CapabilityUndocumented = "capability_undocumented_command"
)

var knownEntries = map[string]bool{"cli": true, "tui": true}

// ValidateDesktopEntryCapabilities checks the matrix itself, before it is
// compared with the binary. A row that names nothing cannot be checked against
// anything, and a duplicate row would let one subcommand be covered twice while
// another was missed.
func ValidateDesktopEntryCapabilities(rows []EntryCapability) error {
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		if row.Entry == "" {
			return &EntryCapabilityRefusal{Code: CapabilityEmptyEntry}
		}
		if !knownEntries[row.Entry] {
			return &EntryCapabilityRefusal{Code: CapabilityUnknownEntry, Subject: row.Entry}
		}
		if row.Name == "" {
			return &EntryCapabilityRefusal{Code: CapabilityEmptyName, Subject: row.Entry}
		}
		if row.Command == "" {
			return &EntryCapabilityRefusal{Code: CapabilityEmptyCommand, Subject: row.Name}
		}
		if seen[row.Command] {
			return &EntryCapabilityRefusal{Code: CapabilityDuplicate, Subject: row.Command}
		}
		seen[row.Command] = true
	}
	return nil
}

// CheckDesktopEntryCapabilities compares the declared matrix with what the
// binary dispatches, in both directions.
//
// A claimed command that is not dispatched would promise an entry nobody can
// use. A dispatched command that is not claimed is an undocumented capability:
// the matrix is how a reader learns an entry exists, so silence is a defect
// too, not a harmless omission.
func CheckDesktopEntryCapabilities(rows []EntryCapability, dispatch []desktopCommand) error {
	if err := ValidateDesktopEntryCapabilities(rows); err != nil {
		return err
	}
	dispatched := make(map[string]bool, len(dispatch))
	for _, command := range dispatch {
		if command.Internal {
			continue
		}
		dispatched[command.Name] = true
	}
	claimed := make(map[string]bool, len(rows))
	for _, row := range rows {
		if !dispatched[row.Command] {
			return &EntryCapabilityRefusal{Code: CapabilityNotDispatch, Subject: row.Command}
		}
		claimed[row.Command] = true
	}
	missing := make([]string, 0, len(dispatched))
	for name := range dispatched {
		if !claimed[name] {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		return &EntryCapabilityRefusal{Code: CapabilityUndocumented, Subject: missing[0]}
	}
	return nil
}
