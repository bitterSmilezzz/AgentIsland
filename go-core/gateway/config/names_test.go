package config

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/ledger"
)

// TestConfigNamesAreBoundedToTheRecord pins the one rule all these names share:
// they are written into a single ledger record, and a record over
// ledger.MaxRecordBytes is refused at write time.
func TestConfigNamesAreBoundedToTheRecord(t *testing.T) {
	// Six names saturated at the bound still fit; one more byte each does not.
	atLimit := configRecord(MaxConfigNameBytes)
	if atLimit > ledger.MaxRecordBytes {
		t.Fatalf("names at the bound must still write: %d > %d", atLimit, ledger.MaxRecordBytes)
	}
	// The bound is chosen against the measured crossover, not a guess: this is
	// the size the old unbounded configuration could reach.
	if got := configRecord(MaxConfigNameBytes * 4 / 3); got <= ledger.MaxRecordBytes {
		t.Fatalf("fixture no longer demonstrates the overflow it exists for: %d", got)
	}
}

func configRecord(nameRunes int) int {
	fill := strings.Repeat("界", nameRunes)
	entry := ledger.Intent{
		Version: ledger.SchemaVersion, ID: strings.Repeat("a", 32), RequestID: strings.Repeat("b", 32),
		Attempt: 2, AtMS: 1796104761518, Token: fill, Model: fill, Upstream: fill,
		Strategy: "weight", Requested: fill, Routing: "alias:" + fill, Project: fill,
		Tags: []string{strings.Repeat("l", gateway.MaxStageNameBytes), "tagged_by:" + strings.Repeat("s", gateway.MaxStageNameBytes)},
	}
	line, err := json.Marshal(entry)
	if err != nil {
		panic(err)
	}
	return len(line)
}

// TestValidateRefusesNamesThatCouldNotBeWritten checks each field reaches the
// same rule, so a new name field cannot quietly skip it.
func TestValidateRefusesNamesThatCouldNotBeWritten(t *testing.T) {
	long := strings.Repeat("界", MaxConfigNameBytes/3+1)
	cases := []struct {
		name string
		mut  func(*Config)
		path string
	}{
		{"upstream", func(c *Config) { c.Upstreams[0].Name = long }, "upstreams[0].name"},
		{"token id", func(c *Config) { c.Tokens[0].ID = long }, "tokens[0].id"},
		{"token project", func(c *Config) { c.Tokens[0].Project = long }, "tokens[0].project"},
		{"route model", func(c *Config) { c.Routes[0].Model = long }, "routes[0].model"},
		{"member", func(c *Config) { c.Routes[0].Members[0] = long }, "routes[0].members[0]"},
		{"alias", func(c *Config) {
			c.Routing.Aliases = append(c.Routing.Aliases, gateway.Alias{Name: long, Model: c.Routes[0].Model})
		}, "routing.aliases[0].name"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := accountProbeConfig("")
			c.mut(&cfg)
			err := Validate(cfg, nil)
			if err == nil {
				t.Fatalf("%s must be refused at load", c.name)
			}
			if !strings.Contains(err.Error(), c.path) || !strings.Contains(err.Error(), fmt.Sprintf("at most %d bytes", MaxConfigNameBytes)) {
				t.Fatalf("the refusal must name %s and the bound: %v", c.path, err)
			}
		})
	}
}
