package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/redact"
)

func sample() Config {
	c := Default()
	c.Upstreams = []Upstream{{Name: "up", BaseURL: "https://api.example.com/v1", AuthRef: "ENV:TEST_KEY", Models: []string{"m"}}}
	c.Tokens = []Token{{ID: "local", Hash: "sha256:abc", AllowModels: []string{"*"}}}
	c.Routes = []Route{{Model: "m", Strategy: gateway.StrategySmart, Members: []string{"up"}}}
	return c
}

func TestDecodeRejectsUnknownFields(t *testing.T) {
	_, err := Decode([]byte("schema_version: 1\nunknown_field: 1\n"))
	if err == nil || !strings.Contains(err.Error(), "unknown_field") {
		t.Fatalf("unknown field must be rejected: %v", err)
	}
}

func TestValidateCollectsAllProblems(t *testing.T) {
	c := Default()
	c.Listen = Listen{Host: "0.0.0.0", Port: 0}
	c.Upstreams = []Upstream{{Name: "", BaseURL: "http://169.254.169.254/latest", AuthRef: "sk-plaintext", Models: nil}}
	err := Validate(c, nil)
	if err == nil {
		t.Fatal("expected invalid")
	}
	for _, want := range []string{"listen.host", "listen.port", "upstreams[0].name", "upstreams[0].base_url", "upstreams[0].auth_ref", "upstreams[0].models"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %s in %v", want, err)
		}
	}
}

func TestValidateAllowsLoopbackPlainHTTP(t *testing.T) {
	c := sample()
	c.Upstreams[0].BaseURL = "http://127.0.0.1:11434/v1"
	if err := Validate(c, nil); err != nil {
		t.Fatalf("loopback http must be allowed: %v", err)
	}
}

func TestValidateRejectsMetadataAndPrivateUpstreams(t *testing.T) {
	for _, host := range []string{"169.254.169.254", "10.0.0.5", "192.168.1.1"} {
		c := sample()
		c.Upstreams[0].BaseURL = "https://" + host + "/v1"
		if err := Validate(c, nil); err == nil {
			t.Errorf("%s must be rejected", host)
		}
	}
}

func TestOmittedUpstreamProtocolDefaultsToChat(t *testing.T) {
	c := sample()
	if c.Upstreams[0].Protocol != "" {
		t.Fatal("omitted protocol must stay empty in config")
	}
	if ProtocolOf(c.Upstreams[0]) != gateway.ProtocolChat {
		t.Fatal("omitted protocol must default to chat")
	}
	if err := Validate(c, nil); err != nil {
		t.Fatalf("defaulted protocol must validate: %v", err)
	}
}

// TestValidateAcceptsEveryWiredProtocol pins the config side of the adapter
// set: a protocol the converter implements must be configurable, and one it
// does not must not be. The Gemini case used to be rejected here while the
// adapter was missing.
func TestValidateAcceptsEveryWiredProtocol(t *testing.T) {
	for _, protocol := range gateway.AllProtocols() {
		c := sample()
		c.Upstreams[0].Protocol = protocol
		if err := Validate(c, nil); err != nil {
			t.Fatalf("%s is wired, so it must validate: %v", protocol, err)
		}
	}
}

func TestValidateRejectsUnknownUpstreamProtocol(t *testing.T) {
	c := sample()
	c.Upstreams[0].Protocol = gateway.Protocol("bogus")
	if err := Validate(c, nil); err == nil || !strings.Contains(err.Error(), "protocol") {
		t.Fatalf("unknown protocol must be rejected: %v", err)
	}
}

func TestValidateRejectsUnknownRouteAndPolicy(t *testing.T) {
	c := sample()
	c.Routes[0].Strategy = gateway.Strategy("bogus")
	c.Routes[0].Members = []string{"not-declared"}
	c.Redaction.Policies = map[redact.Kind]redact.Policy{redact.Kind("bogus"): redact.PolicyPseudonym}
	err := Validate(c, nil)
	if err == nil || !strings.Contains(err.Error(), "routes[0].strategy") || !strings.Contains(err.Error(), "redaction.policies.bogus") {
		t.Fatalf("unexpected validation: %v", err)
	}
}

func TestSchemaVersionAndMigration(t *testing.T) {
	c := sample()
	c.SchemaVersion = 999
	if err := Validate(c, nil); !errors.Is(err, ErrUnsupportedSchema) {
		t.Fatalf("version drift must be rejected: %v", err)
	}
	if _, err := Migrate([]byte("schema_version: 999\n")); !errors.Is(err, ErrUnsupportedSchema) {
		t.Fatalf("future schema must not migrate: %v", err)
	}
	if out, err := Migrate([]byte("schema_version: 1\n")); err != nil || len(out) == 0 {
		t.Fatalf("current schema must pass through: %v", err)
	}
}

func TestPublishAtomicAndReadBack(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	first := sample()
	if err := Publish(path, first); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(before), "auth_ref: ENV:TEST_KEY") {
		t.Fatal("auth_ref missing")
	}
	if strings.Contains(string(before), "TEST_KEY") && !strings.Contains(string(before), "auth_ref") {
		t.Fatal("plaintext secret in config")
	}
	next := sample()
	next.Listen.Port = 4000
	if err := Publish(path, next); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Listen.Port != 4000 {
		t.Fatalf("port: %d", got.Listen.Port)
	}
}

func TestPublishRejectsInvalid(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	bad := sample()
	bad.Listen.Host = "0.0.0.0"
	if err := Publish(path, bad); err == nil {
		t.Fatal("invalid config must not be published")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid config created a file")
	}
}

func TestBackupIsExclusive(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := Publish(path, sample()); err != nil {
		t.Fatal(err)
	}
	if _, err := Backup(path); err != nil {
		t.Fatal(err)
	}
	if _, err := Backup(path); err == nil {
		t.Fatal("second backup must fail (exclusive create)")
	}
}

func TestPreviewIsDeterministic(t *testing.T) {
	a, b := sample(), sample()
	b.Listen.Port = 4000
	d1 := Preview(a, b)
	d2 := Preview(a, b)
	if len(d1) != 1 || d1[0].Path != "listen.port" || d1[0].After != "4000" {
		t.Fatalf("unexpected diff: %+v", d1)
	}
	if len(d1) != len(d2) || d1[0] != d2[0] {
		t.Fatal("diff must be deterministic")
	}
}

func TestStoreUpdateRollsBackOnFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	s, err := NewStore(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(sample(), nil, false); err != nil {
		t.Fatal(err)
	}
	before := s.Current()
	bad := sample()
	bad.Listen.Host = "0.0.0.0"
	if _, err := s.Update(bad, nil, false); err == nil {
		t.Fatal("bad config must fail")
	}
	if s.Current().Listen.Port != before.Listen.Port || s.Current().Listen.Host != before.Listen.Host {
		t.Fatal("in-memory state changed on failed update")
	}
	got, err := Load(path)
	if err != nil || got.Listen.Host != before.Listen.Host {
		t.Fatalf("file changed on failed update: %v %v", got, err)
	}
}
