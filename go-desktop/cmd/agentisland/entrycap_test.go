package main

import (
	"errors"
	"testing"
)

// TestDesktopEntryCapabilitiesMatchTheDispatch is the anchor the entry
// capability matrix was missing for the TUI column: the matrix claims
// "agentisland top" is how a terminal user watches the board, so this binary
// has to dispatch top -- and every other non-internal command it dispatches has
// to be claimed somewhere, or the matrix silently understates the binary.
func TestDesktopEntryCapabilitiesMatchTheDispatch(t *testing.T) {
	if err := CheckDesktopEntryCapabilities(DesktopEntryCapabilities(), desktopCommands()); err != nil {
		t.Fatalf("the declared matrix must match the real dispatch: %v", err)
	}
}

// TestDesktopEntryCapabilitiesRejectAPhantomClaim pins the direction that
// matters to a reader: a matrix row promising a command nobody dispatches.
func TestDesktopEntryCapabilitiesRejectAPhantomClaim(t *testing.T) {
	rows := append(DesktopEntryCapabilities(), EntryCapability{Entry: "tui", Name: "全屏仪表盘", Command: "dashboard"})
	err := CheckDesktopEntryCapabilities(rows, desktopCommands())
	var refusal *EntryCapabilityRefusal
	if !errors.As(err, &refusal) || refusal.Code != CapabilityNotDispatch || refusal.Subject != "dashboard" {
		t.Fatalf("a claimed command that is not dispatched must be refused: %v", err)
	}
}

// TestDesktopEntryCapabilitiesRejectUndocumentedCommand covers the other
// direction: a command the binary dispatches but the matrix never mentions is a
// capability nobody can find.
func TestDesktopEntryCapabilitiesRejectUndocumentedCommand(t *testing.T) {
	dispatch := append(desktopCommands(), desktopCommand{Name: "hidden", Run: func([]string) int { return 0 }})
	err := CheckDesktopEntryCapabilities(DesktopEntryCapabilities(), dispatch)
	var refusal *EntryCapabilityRefusal
	if !errors.As(err, &refusal) || refusal.Code != CapabilityUndocumented || refusal.Subject != "hidden" {
		t.Fatalf("a dispatched but unclaimed command must be refused: %v", err)
	}
}

// TestDesktopEntryCapabilitiesIgnoreInternalCommands keeps plumbing out of the
// matrix: a hook a client invokes is dispatched, but it is not an entry an
// operator can choose, so requiring a row for it would document the wrong thing.
func TestDesktopEntryCapabilitiesIgnoreInternalCommands(t *testing.T) {
	dispatch := append(desktopCommands(), desktopCommand{Name: "plumbing", Internal: true, Run: func([]string) int { return 0 }})
	if err := CheckDesktopEntryCapabilities(DesktopEntryCapabilities(), dispatch); err != nil {
		t.Fatalf("an internal command needs no matrix row: %v", err)
	}
}

// TestDesktopEntryCapabilitiesRejectMalformedRows keeps "declared but empty"
// from passing as covered: a row naming nothing cannot be checked against the
// binary, and a duplicate row would let one command be covered twice while
// another was missed.
func TestDesktopEntryCapabilitiesRejectMalformedRows(t *testing.T) {
	cases := []struct {
		name string
		rows []EntryCapability
		code string
	}{
		{"empty entry", []EntryCapability{{Name: "x", Command: "top"}}, CapabilityEmptyEntry},
		{"unknown entry", []EntryCapability{{Entry: "gui", Name: "x", Command: "top"}}, CapabilityUnknownEntry},
		{"empty name", []EntryCapability{{Entry: "tui", Command: "top"}}, CapabilityEmptyName},
		{"empty command", []EntryCapability{{Entry: "tui", Name: "x"}}, CapabilityEmptyCommand},
		{"duplicate", []EntryCapability{
			{Entry: "tui", Name: "a", Command: "top"},
			{Entry: "cli", Name: "b", Command: "top"},
		}, CapabilityDuplicate},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := ValidateDesktopEntryCapabilities(testCase.rows)
			var refusal *EntryCapabilityRefusal
			if !errors.As(err, &refusal) || refusal.Code != testCase.code {
				t.Fatalf("want %s, got %v", testCase.code, err)
			}
		})
	}
}

// TestDesktopCommandsResolveAliases keeps the flag-shaped spellings working
// after the dispatch became table-driven: --selftest and --version shipped
// before the table existed and scripts still call them.
func TestDesktopCommandsResolveAliases(t *testing.T) {
	for _, name := range []string{"top", "selftest", "--selftest", "version", "--version", "--claude-plan-hook"} {
		if _, ok := lookupDesktopCommand(name); !ok {
			t.Fatalf("%s must resolve to a command", name)
		}
	}
	if _, ok := lookupDesktopCommand("--shell"); ok {
		t.Fatalf("a window flag is not a subcommand")
	}
}
