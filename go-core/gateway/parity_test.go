package gateway

import (
	"encoding/json"
	"os"
	"testing"
)

// The fixtures in testdata are produced by the Rust implementation
// (app/src-tauri/src/gateway_fixture.rs). Both sides must agree on the same
// inputs: a rule is only ported once Rust and Go return the same decision.

func readFixture(t *testing.T, name string, target any) {
	t.Helper()
	directory := "testdata"
	// The gate regenerates the fixtures from Rust and points the tests at
	// that directory, so a stale committed fixture cannot pass.
	if override := os.Getenv("AGENTISLAND_GATEWAY_FIXTURE_DIR"); override != "" {
		directory = override
	}
	data, err := os.ReadFile(directory + "/" + name)
	if err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	if err := json.Unmarshal(data, target); err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
}

func TestProtocolMatrixMatchesRust(t *testing.T) {
	var fixtures []struct {
		Protocol   string `json:"protocol"`
		Capability string `json:"capability"`
		Support    string `json:"support"`
	}
	readFixture(t, "protocol.json", &fixtures)
	if len(fixtures) != 20 {
		t.Fatalf("fixture: got %d cells, want 20", len(fixtures))
	}
	rows := Matrix()
	if len(rows) != len(fixtures) {
		t.Fatalf("matrix: got %d rows, want %d", len(rows), len(fixtures))
	}
	for index, fixture := range fixtures {
		row := rows[index]
		if string(row.Protocol) != fixture.Protocol ||
			string(row.Capability) != fixture.Capability ||
			string(row.Support) != fixture.Support {
			t.Fatalf("cell %d: got %+v, want %+v", index, row, fixture)
		}
	}
}

func TestRoutingSelectionMatchesRust(t *testing.T) {
	var fixtures []struct {
		Case struct {
			Label         string      `json:"label"`
			Strategy      string      `json:"strategy"`
			RotationIndex uint64      `json:"rotation_index"`
			Candidates    []Candidate `json:"candidates"`
		} `json:"case"`
		Result struct {
			Index     int  `json:"index"`
			Exhausted bool `json:"exhausted"`
		} `json:"result"`
	}
	readFixture(t, "routing.json", &fixtures)
	if len(fixtures) == 0 {
		t.Fatal("fixture: empty")
	}
	for index, fixture := range fixtures {
		selection := Strategy(fixture.Case.Strategy).
			Select(fixture.Case.Candidates, fixture.Case.RotationIndex)
		if selection.Exhausted != fixture.Result.Exhausted {
			t.Fatalf("case %d (%s/%s): exhausted got %v want %v",
				index, fixture.Case.Label, fixture.Case.Strategy,
				selection.Exhausted, fixture.Result.Exhausted)
		}
		if !fixture.Result.Exhausted && selection.Index != fixture.Result.Index {
			t.Fatalf("case %d (%s/%s): index got %d want %d",
				index, fixture.Case.Label, fixture.Case.Strategy,
				selection.Index, fixture.Result.Index)
		}
	}
}

func TestGroupValidationMatchesRust(t *testing.T) {
	var fixtures []struct {
		Case struct {
			Label    string              `json:"label"`
			Root     string              `json:"root"`
			Edges    map[string][]string `json:"edges"`
			MaxDepth int                 `json:"max_depth"`
		} `json:"case"`
		Result struct {
			OK     bool    `json:"ok"`
			Reason *string `json:"reason"`
		} `json:"result"`
	}
	readFixture(t, "group_validate.json", &fixtures)
	if len(fixtures) == 0 {
		t.Fatal("fixture: empty")
	}
	for index, fixture := range fixtures {
		edges := fixture.Case.Edges
		err := ValidateGroup(fixture.Case.Root, func(name string) []string {
			return edges[name]
		}, fixture.Case.MaxDepth)
		if fixture.Result.OK {
			if err != nil {
				t.Fatalf("case %d (%s): got error %v, want accepted",
					index, fixture.Case.Label, err)
			}
			continue
		}
		if err == nil {
			t.Fatalf("case %d (%s): accepted, want refusal %q",
				index, fixture.Case.Label, *fixture.Result.Reason)
		}
		if err.Error() != *fixture.Result.Reason {
			t.Fatalf("case %d (%s): got reason %q want %q",
				index, fixture.Case.Label, err.Error(), *fixture.Result.Reason)
		}
	}
}

func TestGroupFlattenMatchesRust(t *testing.T) {
	type member struct {
		Kind      string     `json:"kind"`
		Group     string     `json:"group"`
		Candidate *Candidate `json:"candidate"`
	}
	var fixtures []struct {
		Case struct {
			Label    string              `json:"label"`
			Root     string              `json:"root"`
			Members  map[string][]member `json:"members"`
			MaxDepth int                 `json:"max_depth"`
		} `json:"case"`
		Result struct {
			Candidates []Candidate `json:"candidates"`
			Error      *string     `json:"error"`
		} `json:"result"`
	}
	readFixture(t, "group_flatten.json", &fixtures)
	if len(fixtures) == 0 {
		t.Fatal("fixture: empty")
	}
	for index, fixture := range fixtures {
		members := fixture.Case.Members
		resolver := func(name string) []Member {
			list := members[name]
			resolved := make([]Member, 0, len(list))
			for _, item := range list {
				switch item.Kind {
				case "leaf":
					resolved = append(resolved, Member{Kind: MemberLeaf, Leaf: item.Candidate})
				case "group":
					resolved = append(resolved, Member{Kind: MemberGroup, Group: item.Group})
				}
			}
			return resolved
		}
		edges := func(name string) []string {
			groups := []string{}
			for _, item := range members[name] {
				if item.Kind == "group" {
					groups = append(groups, item.Group)
				}
			}
			return groups
		}
		flat, err := FlattenGroup(fixture.Case.Root, resolver, edges, fixture.Case.MaxDepth)
		if fixture.Result.Error != nil {
			if err == nil || err.Error() != *fixture.Result.Error {
				t.Fatalf("case %d: got %v, want error %q",
					index, err, *fixture.Result.Error)
			}
			continue
		}
		if err != nil {
			t.Fatalf("case %d: %v", index, err)
		}
		if len(flat) != len(fixture.Result.Candidates) {
			t.Fatalf("case %d: got %d candidates, want %d",
				index, len(flat), len(fixture.Result.Candidates))
		}
		for position, candidate := range flat {
			want := fixture.Result.Candidates[position]
			if candidate.Name != want.Name {
				t.Fatalf("case %d position %d: got %q want %q",
					index, position, candidate.Name, want.Name)
			}
		}
	}
}

func TestRetryClassificationMatchesRust(t *testing.T) {
	var fixtures []struct {
		Case struct {
			Failure      Failure `json:"failure"`
			PriorRetries uint32  `json:"prior_retries"`
		} `json:"case"`
		Result struct {
			Eligibility   string `json:"eligibility"`
			AutoRetryable bool   `json:"auto_retryable"`
			Budget        bool   `json:"budget"`
		} `json:"result"`
	}
	readFixture(t, "retry.json", &fixtures)
	if len(fixtures) == 0 {
		t.Fatal("fixture: empty")
	}
	for index, fixture := range fixtures {
		eligibility := Classify(fixture.Case.Failure)
		if string(eligibility) != fixture.Result.Eligibility {
			t.Fatalf("case %d (%s): got %q want %q", index,
				fixture.Case.Failure.Kind, eligibility, fixture.Result.Eligibility)
		}
		if eligibility.AutoRetryable() != fixture.Result.AutoRetryable {
			t.Fatalf("case %d (%s): auto retryable got %v want %v", index,
				fixture.Case.Failure.Kind,
				eligibility.AutoRetryable(), fixture.Result.AutoRetryable)
		}
		if Budget(eligibility, fixture.Case.PriorRetries) != fixture.Result.Budget {
			t.Fatalf("case %d (%s): budget got %v want %v", index,
				fixture.Case.Failure.Kind,
				Budget(eligibility, fixture.Case.PriorRetries), fixture.Result.Budget)
		}
	}
}

func TestFallbackChainMatchesRust(t *testing.T) {
	var fixtures []struct {
		Case struct {
			Label       string   `json:"label"`
			Chain       []string `json:"chain"`
			Eligibility string   `json:"eligibility"`
		} `json:"case"`
		Result struct {
			Valid          bool    `json:"valid"`
			Refusal        *string `json:"refusal"`
			First          *string `json:"first"`
			Next           *string `json:"next"`
			NextUnknown    *string `json:"next_unknown"`
			ShouldFallback *bool   `json:"should_fallback"`
		} `json:"result"`
	}
	readFixture(t, "fallback.json", &fixtures)
	if len(fixtures) == 0 {
		t.Fatal("fixture: empty")
	}
	for index, fixture := range fixtures {
		if fixture.Result.ShouldFallback != nil {
			got := ShouldFallback(Eligibility(fixture.Case.Eligibility))
			if got != *fixture.Result.ShouldFallback {
				t.Fatalf("case %d: should fallback got %v want %v",
					index, got, *fixture.Result.ShouldFallback)
			}
			continue
		}
		err := ValidateChain(fixture.Case.Chain)
		if fixture.Result.Valid {
			if err != nil {
				t.Fatalf("case %d (%s): got %v, want accepted",
					index, fixture.Case.Label, err)
			}
		} else {
			if err == nil {
				t.Fatalf("case %d (%s): accepted, want refusal %q",
					index, fixture.Case.Label, *fixture.Result.Refusal)
			}
			if err.Error() != *fixture.Result.Refusal {
				t.Fatalf("case %d (%s): got reason %q want %q",
					index, fixture.Case.Label, err.Error(), *fixture.Result.Refusal)
			}
		}
		first, hasFirst := FirstCandidate(fixture.Case.Chain)
		if fixture.Result.First == nil {
			if hasFirst {
				t.Fatalf("case %d: got first %q, want none", index, first)
			}
		} else if !hasFirst || first != *fixture.Result.First {
			t.Fatalf("case %d: got first %q want %q", index, first, *fixture.Result.First)
		}
		next, hasNext := NextCandidate(fixture.Case.Chain, "primary")
		if fixture.Result.Next == nil {
			if hasNext {
				t.Fatalf("case %d: got next %q, want none", index, next)
			}
		} else if !hasNext || next != *fixture.Result.Next {
			t.Fatalf("case %d: got next %q want %q", index, next, *fixture.Result.Next)
		}
		unknown, hasUnknown := NextCandidate(fixture.Case.Chain, "unknown")
		if fixture.Result.NextUnknown == nil {
			if hasUnknown {
				t.Fatalf("case %d: got unknown %q, want none", index, unknown)
			}
		} else if !hasUnknown || unknown != *fixture.Result.NextUnknown {
			t.Fatalf("case %d: got unknown %q want %q",
				index, unknown, *fixture.Result.NextUnknown)
		}
	}
}

func TestRuleMatchingMatchesRust(t *testing.T) {
	var fixtures []struct {
		Case struct {
			Label string `json:"label"`
			Rule  Rule   `json:"rule"`
			Facts Facts  `json:"facts"`
		} `json:"case"`
		Result struct {
			Matches bool `json:"matches"`
		} `json:"result"`
	}
	readFixture(t, "rule_matches.json", &fixtures)
	if len(fixtures) == 0 {
		t.Fatal("fixture: empty")
	}
	for index, fixture := range fixtures {
		got := fixture.Case.Rule.Matches(fixture.Case.Facts)
		if got != fixture.Result.Matches {
			t.Fatalf("case %d (%s/%s): got %v want %v", index,
				fixture.Case.Label, fixture.Case.Rule.Name, got, fixture.Result.Matches)
		}
	}
}

func TestRoutingDecisionMatchesRust(t *testing.T) {
	var fixtures []struct {
		Case struct {
			Label string `json:"label"`
			Rules []Rule `json:"rules"`
			Steps []struct {
				Facts  Facts  `json:"facts"`
				Intent Intent `json:"intent"`
				Round  uint64 `json:"round"`
				Mode   string `json:"mode"`
			} `json:"steps"`
		} `json:"case"`
		Result struct {
			Steps []struct {
				Target   *string `json:"target"`
				Source   *string `json:"source"`
				Unrouted bool    `json:"unrouted"`
			} `json:"steps"`
		} `json:"result"`
	}
	readFixture(t, "conditions.json", &fixtures)
	if len(fixtures) == 0 {
		t.Fatal("fixture: empty")
	}
	for index, fixture := range fixtures {
		if len(fixture.Case.Steps) != len(fixture.Result.Steps) {
			t.Fatalf("case %d: %d steps, want %d", index,
				len(fixture.Case.Steps), len(fixture.Result.Steps))
		}
		sticky := &Sticky{}
		for position, step := range fixture.Case.Steps {
			mode := RoutingNormal
			if step.Mode == "strict" {
				mode = RoutingStrict
			}
			got := RouteWithMode(
				fixture.Case.Rules, step.Facts, step.Intent, step.Round, sticky, mode)
			want := fixture.Result.Steps[position]
			if got.Unrouted != want.Unrouted {
				t.Fatalf("case %d step %d: unrouted got %v want %v", index, position,
					got.Unrouted, want.Unrouted)
			}
			if want.Target == nil {
				if got.Target != "" {
					t.Fatalf("case %d step %d: got target %q, want none",
						index, position, got.Target)
				}
				continue
			}
			if got.Target != *want.Target {
				t.Fatalf("case %d step %d: got target %q want %q",
					index, position, got.Target, *want.Target)
			}
			if want.Source != nil && got.Source != *want.Source {
				t.Fatalf("case %d step %d: got source %q want %q",
					index, position, got.Source, *want.Source)
			}
		}
	}
}

func TestPathWithinMatchesRust(t *testing.T) {
	var fixtures []struct {
		Case struct {
			Root string `json:"root"`
			Path string `json:"path"`
		} `json:"case"`
		Result struct {
			Within bool `json:"within"`
		} `json:"result"`
	}
	readFixture(t, "path_within.json", &fixtures)
	if len(fixtures) == 0 {
		t.Fatal("fixture: empty")
	}
	for index, fixture := range fixtures {
		got := PathWithin(fixture.Case.Root, fixture.Case.Path)
		if got != fixture.Result.Within {
			t.Fatalf("case %d (%q within %q): got %v want %v", index,
				fixture.Case.Path, fixture.Case.Root, got, fixture.Result.Within)
		}
	}
}
