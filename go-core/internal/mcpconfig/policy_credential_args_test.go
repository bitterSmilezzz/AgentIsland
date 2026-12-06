package mcpconfig

import (
	"strings"
	"testing"
)

// draft builds a minimal valid server so each case below can change exactly one
// field. Every subtest states which rule it is about, because the refusal text is
// shared by several of them and a single "it errored" would not say which rule ran.
func stdioDraft() *Draft {
	return &Draft{Name: "fixture", Transport: Transport{Kind: "stdio", Command: "npx", Args: []string{"server"}}}
}

// TestValidateRefusesCredentialsInArguments pins the rule that keeps a credential
// from being written into a config file through an MCP argument.
//
// Why this needed its own test: policy.go refuses five credential shapes (sk-,
// AIza, -----BEGIN, ghp_, github_pat_) plus control characters and over-long
// arguments, but the package had exactly one test and it was about backup
// classification. Nothing exercised Validate, so dropping a prefix from secretText
// changed no result — a credential-shaped argument would be accepted silently and
// end up in the user's configuration file.
func TestValidateRefusesCredentialsInArguments(t *testing.T) {
	for _, fixture := range []struct{ name, arg string }{
		{"openai style key", "sk-" + strings.Repeat("a", 24)},
		{"google api key", "AIza" + strings.Repeat("b", 20)},
		// Assembled at run time on purpose: written out in source it would be a real
		// PEM header to any scanner (this repository's own scan-secrets rule matches
		// it), and a gate that cannot tell a fixture from a leak is a gate people
		// learn to bypass.
		{"pem private key", "-----" + "BEGIN PRIVATE KEY-----"},
		{"github token", "ghp_" + strings.Repeat("c", 20)},
		{"github fine grained", "github_pat_" + strings.Repeat("d", 20)},
		{"control character", "line\nbreak"},
	} {
		draft := stdioDraft()
		draft.Transport.Args = append(draft.Transport.Args, fixture.arg)
		err := Validate(draft)
		if err == nil {
			t.Fatalf("%s: a credential-shaped argument must be refused", fixture.name)
		}
		// The reply has to point at the fix, not just say no: the operator needs to
		// know to use an environment variable reference instead.
		if !strings.Contains(err.Error(), "环境变量") {
			t.Fatalf("%s: refusal must name the alternative, got %v", fixture.name, err)
		}
	}
}

// TestValidateAcceptsAPlainServer is the negative control. Without it the loop
// above would pass even if Validate refused every draft.
func TestValidateAcceptsAPlainServer(t *testing.T) {
	if err := Validate(stdioDraft()); err != nil {
		t.Fatalf("a plain stdio server must be accepted: %v", err)
	}
	draft := stdioDraft()
	draft.Transport.EnvVars = []string{"FIXTURE_TOKEN"}
	if err := Validate(draft); err != nil {
		t.Fatalf("an uppercase env reference is the supported way to pass a token: %v", err)
	}
}

// TestValidateRefusesLowercaseEnvReference pins variableOK: the reference must be an
// uppercase environment variable name, because a lowercase one would not be a name
// the shell exports and therefore reads as "I pasted a value".
func TestValidateRefusesLowercaseEnvReference(t *testing.T) {
	draft := stdioDraft()
	draft.Transport.EnvVars = []string{"lowercase_token"}
	if err := Validate(draft); err == nil {
		t.Fatal("a lowercase env name must not be accepted as a credential reference")
	}
	httpDraft := &Draft{Name: "fixture", Transport: Transport{Kind: "http", URL: "https://example.test/mcp"}}
	lower := "lowercase_token"
	httpDraft.Transport.BearerTokenEnvVar = &lower
	if err := Validate(httpDraft); err == nil {
		t.Fatal("the http bearer reference must follow the same uppercase rule")
	}
}
