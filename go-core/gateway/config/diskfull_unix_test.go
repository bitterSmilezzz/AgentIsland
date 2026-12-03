//go:build darwin || linux

package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The Go main line's OPS-01 gate list had no injectable atomic-write failure.
// Every existing "the write failed" case fails before the staged file receives
// a single byte — a read-only directory refuses the open, a closed descriptor
// refuses the first write. That leaves the half that matters untested: the
// staged bytes are already partially on disk when the failure arrives, which is
// the shape a genuinely full disk produces. A publish that mishandles that case
// either leaves a truncated config where a working one used to be, or leaks a
// fragment next to it.
//
// The limit is injected with RLIMIT_FSIZE. Two properties of that limit force a
// child process: it can only be lowered irreversibly (raising it again requires
// the privilege we are modelling the absence of), and exceeding it raises
// SIGXFSZ, whose Go default action is process exit. So the interesting halves
// run in a re-exec of this test binary, and the child reports values while the
// parent owns every assertion — a child that quietly gave up cannot satisfy them.

// diskfullHelperEnv marks the re-exec'd child; its value names the scenario.
const diskfullHelperEnv = "AGENTISLAND_CONFIG_DISKFULL_HELPER"

// diskfullHelperDirEnv and diskfullHelperLimitEnv carry the fixture's directory
// and the injected limit, so the child needs no knowledge of the parent's state.
const (
	diskfullHelperDirEnv   = "AGENTISLAND_CONFIG_DISKFULL_DIR"
	diskfullHelperLimitEnv = "AGENTISLAND_CONFIG_DISKFULL_LIMIT"
)

// diskfullVerdict is what the child reports. It carries measurements, never
// conclusions.
type diskfullVerdict struct {
	Stage        string   `json:"stage"`
	Err          string   `json:"err"`
	Limit        int64    `json:"limit"`
	EncodedBytes int      `json:"encoded_bytes"`
	ProbeBytes   int      `json:"probe_bytes"`
	PublishErr   string   `json:"publish_err"`
	Original     string   `json:"original"`
	Files        []string `json:"files"`
}

// runDiskfullChild is the child half. It always exits 0 when it managed to
// report: every interesting fact lives in the verdict, not in the exit code.
func runDiskfullChild(scenario string) int {
	dir := os.Getenv(diskfullHelperDirEnv)
	limit, parseErr := strconv.ParseInt(os.Getenv(diskfullHelperLimitEnv), 10, 64)
	if dir == "" || parseErr != nil || limit <= 0 {
		reportDiskfull(diskfullVerdict{Stage: "setup", Err: "missing directory or limit"})
		return 0
	}
	ignoreFileSizeSignal()
	if err := setFileSizeLimit(limit); err != nil {
		reportDiskfull(diskfullVerdict{Stage: "rlimit", Err: err.Error()})
		return 0
	}
	v := diskfullVerdict{Limit: limit, Stage: scenario}
	if data, err := Encode(sample()); err == nil {
		v.EncodedBytes = len(data)
	}
	// The probe separates "the limit is too small for anything to be written"
	// from "the write got going and then died". Only the second is a partial
	// write, and only the second is what a full disk looks like.
	if n, err := probePartialWrite(dir, int64(v.EncodedBytes)); err == nil || n > 0 {
		v.ProbeBytes = n
	}
	path := filepath.Join(dir, "config.yaml")
	switch scenario {
	case "republish":
		// A readable original is the point of this scenario: the guarantee is
		// that the operator keeps what they verified before.
		if err := os.WriteFile(path, []byte("schema_version: 1\nlisten:\n  host: 127.0.0.1\n  port: 4111\n"), 0o600); err != nil {
			reportDiskfull(diskfullVerdict{Stage: "seed", Err: err.Error()})
			return 0
		}
		if data, err := os.ReadFile(path); err == nil {
			v.Original = string(data)
		}
	case "first-publish":
	default:
		reportDiskfull(diskfullVerdict{Stage: "unknown-scenario", Err: scenario})
		return 0
	}
	if err := Publish(path, sample()); err != nil {
		v.PublishErr = err.Error()
	}
	v.Files = listFiles(dir)
	reportDiskfull(v)
	return 0
}

// probePartialWrite writes the encoded size under the limit and reports how far
// it got. It cleans up after itself so it cannot be confused with a fragment
// the product code left behind.
func probePartialWrite(dir string, want int64) (int, error) {
	file, err := os.CreateTemp(dir, ".probe-*")
	if err != nil {
		return 0, err
	}
	name := file.Name()
	defer os.Remove(name)
	defer file.Close()
	buf := bytes.Repeat([]byte("a"), int(want))
	n, err := file.Write(buf)
	return n, err
}

func listFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names
}

func reportDiskfull(v diskfullVerdict) {
	data, err := json.Marshal(v)
	if err != nil {
		fmt.Fprintf(os.Stdout, "{\"stage\":\"marshal\",\"err\":%q}\n", err.Error())
		return
	}
	fmt.Fprintf(os.Stdout, "%s\n", data)
}

// driveDiskfullChild runs one child and returns its verdict plus the directory
// it was given. The directory is returned so the parent can look at the real
// filesystem instead of trusting the child's own listing.
func driveDiskfullChild(t *testing.T, scenario string, limit int64) (diskfullVerdict, string) {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0])
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		diskfullHelperEnv+"="+scenario,
		diskfullHelperDirEnv+"="+dir,
		diskfullHelperLimitEnv+"="+strconv.FormatInt(limit, 10),
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	if runErr != nil && !errors.Is(runErr, &exec.ExitError{}) {
		var exitErr *exec.ExitError
		if !errors.As(runErr, &exitErr) {
			t.Fatalf("the injected-limit child could not be started: %v (%s)", runErr, stderr.String())
		}
	}
	var verdict diskfullVerdict
	found := false
	for _, line := range strings.Split(stdout.String(), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		if err := json.Unmarshal([]byte(line), &verdict); err != nil {
			t.Fatalf("the child's verdict is not JSON: %v (%q)", err, line)
		}
		found = true
		break
	}
	if !found {
		t.Fatalf("the child reported nothing; stderr=%q stdout=%q", stderr.String(), stdout.String())
	}
	if runErr != nil {
		// The write limit kills the process when SIGXFSZ is not ignored; a
		// child that died before reporting is a fixture failure, not a finding.
		if verdict.Stage == "" {
			t.Fatalf("the child died before reporting under RLIMIT_FSIZE: %v (%s)", runErr, stderr.String())
		}
	}
	return verdict, dir
}

// TestPublishKeepsTheOriginalWhenTheStagedWriteFailsHalfWay pins the half a
// read-only directory cannot reach: bytes for the new config are already on
// disk when the write dies.
func TestPublishKeepsTheOriginalWhenTheStagedWriteFailsHalfWay(t *testing.T) {
	const limit = 512
	v, dir := driveDiskfullChild(t, "republish", limit)
	if v.Stage != "republish" {
		t.Fatalf("the child did not reach the scenario: %+v", v)
	}
	if v.EncodedBytes <= limit {
		t.Fatalf("the fixture must not fit the limit, or nothing partial happens: %d <= %d", v.EncodedBytes, limit)
	}
	if v.ProbeBytes <= 0 || int64(v.ProbeBytes) >= int64(v.EncodedBytes) {
		t.Fatalf("the limit must allow a partial write, not a whole one: probe wrote %d of %d", v.ProbeBytes, v.EncodedBytes)
	}
	if v.PublishErr == "" {
		t.Fatalf("a publish that cannot finish must report an error, got none (files: %v)", v.Files)
	}
	if !strings.Contains(strings.ToLower(v.PublishErr), fileTooLargeErrText()) {
		t.Fatalf("the failure must be the injected one, not a different refusal: %q", v.PublishErr)
	}
	if v.Original == "" {
		t.Fatalf("the fixture seeded no original to protect: %+v", v)
	}
	onDisk, err := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("the original must still be readable after a failed publish: %v", err)
	}
	if string(onDisk) != v.Original {
		t.Fatalf("the failed publish rewrote the original:\n got %q\nwant %q", onDisk, v.Original)
	}
	if leaked := strayFiles(v.Files); len(leaked) != 0 {
		t.Fatalf("a failed publish left staged fragments next to the config: %v", leaked)
	}
}

// TestPublishDoesNotCreateAConfigWhenTheStagedWriteFailsHalfWay is the first
// publish's half of the same guarantee: there was nothing to preserve, so the
// requirement is the opposite — a path that did not exist must not exist
// afterwards either.
func TestPublishDoesNotCreateAConfigWhenTheStagedWriteFailsHalfWay(t *testing.T) {
	const limit = 512
	v, dir := driveDiskfullChild(t, "first-publish", limit)
	if v.Stage != "first-publish" {
		t.Fatalf("the child did not reach the scenario: %+v", v)
	}
	if v.ProbeBytes <= 0 || int64(v.ProbeBytes) >= int64(v.EncodedBytes) {
		t.Fatalf("the limit must allow a partial write, not a whole one: probe wrote %d of %d", v.ProbeBytes, v.EncodedBytes)
	}
	if v.PublishErr == "" {
		t.Fatalf("a publish that cannot finish must report an error, got none (files: %v)", v.Files)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a config file appeared despite the write failing: %v", err)
	}
	if leaked := strayFiles(v.Files); len(leaked) != 0 {
		t.Fatalf("a failed publish left staged fragments behind: %v", leaked)
	}
}

// strayFiles are entries that must not survive a refused publish: neither a
// staged fragment nor a config that was never published before.
func strayFiles(files []string) []string {
	out := make([]string, 0, len(files))
	for _, name := range files {
		if name == "config.yaml" {
			// The caller decides what an existing config means per scenario.
			continue
		}
		out = append(out, name)
	}
	return out
}
