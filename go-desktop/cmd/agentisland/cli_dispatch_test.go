package main

import "testing"

// TestSelectDesktopCommandPinsArgvRules pins what each argv actually reaches.
//
// Before this test the only check on dispatch was the two-way comparison
// between the entry capability matrix and the table: that proves the two
// declarations agree, not that any argv resolves to the command it should.
// The rules under test are the ones a user can hit:
//
//   - a name and each of its flag-shaped aliases both resolve;
//   - a NoExtraArgs command answers only when it is the entire command line,
//     so extra arguments still reach the window's own flag parsing;
//   - commands without NoExtraArgs (top, selftest) receive the remaining
//     arguments unchanged;
//   - an unknown word or an empty argv is not dispatched at all.
func TestSelectDesktopCommandPinsArgvRules(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		want       string
		rest       []string
		dispatched bool
	}{
		{"plain name", []string{"version"}, "version", []string{}, true},
		{"alias", []string{"--version"}, "version", []string{}, true},
		{"arity rule blocks a flag after version", []string{"version", "--json"}, "", nil, false},
		{"internal hook dispatches for its own argv", []string{"claude-plan-hook"}, "claude-plan-hook", []string{}, true},
		{"arity rule blocks extra args after the hook", []string{"claude-plan-hook", "x"}, "", nil, false},
		{"command without the arity rule takes arguments", []string{"top", "--once"}, "top", []string{"--once"}, true},
		{"bare command passes no arguments", []string{"top"}, "top", []string{}, true},
		{"selftest takes arguments too", []string{"selftest", "--retries", "2"}, "selftest", []string{"--retries", "2"}, true},
		{"window flag is not a command", []string{"--shell", "island"}, "", nil, false},
		{"unknown word falls through", []string{"nonsense"}, "", nil, false},
		{"empty argv falls through", nil, "", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			command, rest, ok := selectDesktopCommand(tc.args)
			if ok != tc.dispatched {
				t.Fatalf("dispatched = %v, want %v (argv %#v)", ok, tc.dispatched, tc.args)
			}
			if !ok {
				return
			}
			if command.Name != tc.want {
				t.Fatalf("command = %q, want %q", command.Name, tc.want)
			}
			if command.Run == nil {
				t.Fatalf("%q has no Run: a dispatched command must execute something", command.Name)
			}
			if len(rest) != len(tc.rest) {
				t.Fatalf("rest = %#v, want %#v", rest, tc.rest)
			}
			for i := range tc.rest {
				if rest[i] != tc.rest[i] {
					t.Fatalf("rest[%d] = %q, want %q", i, rest[i], tc.rest[i])
				}
			}
		})
	}
}
