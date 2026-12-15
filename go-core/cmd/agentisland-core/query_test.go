package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"agentisland.local/core/gateway/ledger"
)

func runQueryCapture(t *testing.T, args []string) (int, []ledger.Entry) {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	code := runGatewayQuery(args)
	w.Close()
	os.Stdout = old
	data, _ := io.ReadAll(r)
	if code != 0 {
		return code, nil
	}
	var out struct {
		Entries []ledger.Entry `json:"entries"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("query output is not JSON: %v (%s)", err, data)
	}
	return code, out.Entries
}

func writeQueryFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	lg, err := ledger.New(filepath.Join(dir, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	if err := lg.WriteIntent(ledger.Intent{ID: "a", AtMS: 1000, Model: "m1", Requested: "alias", Upstream: "u1"}); err != nil {
		t.Fatal(err)
	}
	if err := lg.WriteResult(ledger.Result{ID: "a", Status: ledger.StatusOK, DurationMS: 40}); err != nil {
		t.Fatal(err)
	}
	if err := lg.WriteIntent(ledger.Intent{ID: "b", AtMS: 2000, Model: "m2", Upstream: "u1"}); err != nil {
		t.Fatal(err)
	}
	if err := lg.WriteResult(ledger.Result{ID: "b", Status: ledger.StatusOK, DurationMS: 900}); err != nil {
		t.Fatal(err)
	}
	if err := lg.WriteIntent(ledger.Intent{ID: "c", AtMS: 3000, Model: "m1", Upstream: "u2"}); err != nil {
		t.Fatal(err)
	}
	if err := lg.WriteResult(ledger.Result{ID: "c", Status: ledger.StatusFailed, DurationMS: 5000, ErrorClass: "timeout"}); err != nil {
		t.Fatal(err)
	}
	// d has an intent but no result: interrupted, no duration.
	if err := lg.WriteIntent(ledger.Intent{ID: "d", AtMS: 4000, Model: "m1", Upstream: "u1"}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func entryIDs(entries []ledger.Entry) string {
	s := ""
	for _, e := range entries {
		s += e.ID
	}
	return s
}

func TestGatewayQueryFiltersByModelAndUpstream(t *testing.T) {
	dir := writeQueryFixture(t)
	code, got := runQueryCapture(t, []string{"--state-dir", dir, "--model", "m1"})
	if code != 0 || entryIDs(got) != "acd" {
		t.Fatalf("code=%d ids=%s", code, entryIDs(got))
	}
	code, got = runQueryCapture(t, []string{"--state-dir", dir, "--model", "m1", "--upstream", "u1"})
	if code != 0 || entryIDs(got) != "ad" {
		t.Fatalf("AND filter: code=%d ids=%s", code, entryIDs(got))
	}
	code, got = runQueryCapture(t, []string{"--state-dir", dir, "--requested", "alias"})
	if code != 0 || entryIDs(got) != "a" {
		t.Fatalf("requested filter: code=%d ids=%s", code, entryIDs(got))
	}
}

func TestGatewayQueryBoundsTimeHalfOpen(t *testing.T) {
	dir := writeQueryFixture(t)
	code, got := runQueryCapture(t, []string{"--state-dir", dir, "--since-ms", "1000", "--until-ms", "3000"})
	if code != 0 || entryIDs(got) != "ab" {
		t.Fatalf("code=%d ids=%s", code, entryIDs(got))
	}
	code, got = runQueryCapture(t, []string{"--state-dir", dir, "--until-ms", "1000"})
	if code != 0 || len(got) != 0 {
		t.Fatalf("empty window must return an empty list: code=%d n=%d", code, len(got))
	}
}

func TestGatewayQueryStatusCodesAndDuration(t *testing.T) {
	dir := writeQueryFixture(t)
	code, got := runQueryCapture(t, []string{"--state-dir", dir, "--status", "interrupted"})
	if code != 0 || entryIDs(got) != "d" {
		t.Fatalf("interrupted status: code=%d ids=%s", code, entryIDs(got))
	}
	code, got = runQueryCapture(t, []string{"--state-dir", dir, "--codes", "TIMEOUT,refused"})
	if code != 0 || entryIDs(got) != "c" {
		t.Fatalf("codes case-insensitive set: code=%d ids=%s", code, entryIDs(got))
	}
	code, got = runQueryCapture(t, []string{"--state-dir", dir, "--min-duration-ms", "100", "--max-duration-ms", "1000"})
	if code != 0 || entryIDs(got) != "b" {
		t.Fatalf("measured duration range excludes interrupted: code=%d ids=%s", code, entryIDs(got))
	}
}

func TestGatewayQueryRejectsBadBoundsAndUsage(t *testing.T) {
	dir := writeQueryFixture(t)
	if code, _ := runQueryCapture(t, []string{"--state-dir", dir, "--since-ms", "3000", "--until-ms", "1000"}); code != 2 {
		t.Fatalf("reversed time bounds must be a usage error, got %d", code)
	}
	if code, _ := runQueryCapture(t, []string{"--state-dir", dir, "--min-duration-ms", "500", "--max-duration-ms", "100"}); code != 2 {
		t.Fatalf("reversed duration bounds must be a usage error, got %d", code)
	}
	if code, _ := runQueryCapture(t, []string{}); code != 2 {
		t.Fatalf("missing state dir must be a usage error, got %d", code)
	}
	if code, _ := runQueryCapture(t, []string{"--state-dir", dir, "extra"}); code != 2 {
		t.Fatalf("positional args must be refused, got %d", code)
	}
}

func TestGatewayQueryZeroFilterPrintsAllInJournalOrder(t *testing.T) {
	dir := writeQueryFixture(t)
	code, got := runQueryCapture(t, []string{"--state-dir", dir})
	if code != 0 || entryIDs(got) != "abcd" {
		t.Fatalf("zero filter: code=%d ids=%s", code, entryIDs(got))
	}
}
