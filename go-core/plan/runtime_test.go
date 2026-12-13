//go:build darwin

package plan

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newRuntimeFixture(t *testing.T) (*Runtime, string) {
	t.Helper()
	fixture := newConfigFixture(t)
	base, err := os.MkdirTemp("/tmp", "aisl-runtime-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	endpoint := filepath.Join(base, "socket")
	if err := os.MkdirAll(endpoint, 0o700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "projects")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, planSession+".jsonl")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	runtime := NewRuntime(fixture.store, endpoint, []string{root})
	return runtime, path
}

func enableFixture(t *testing.T, runtime *Runtime) string {
	t.Helper()
	observed, err := runtime.config.Observe()
	if err != nil {
		t.Fatal(err)
	}
	preview, err := runtime.config.Preview(ActionEnable, observed.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.config.Apply(preview.PlanID); err != nil {
		t.Fatal(err)
	}
	current, err := runtime.config.Observe()
	if err != nil {
		t.Fatal(err)
	}
	return current.Revision
}

func TestRuntimeResumePauseAndCapture(t *testing.T) {
	runtime, path := newRuntimeFixture(t)
	revision := enableFixture(t, runtime)
	if err := runtime.Resume(revision); err != nil {
		t.Fatalf("resume: %v", err)
	}
	status := runtime.Status()
	if status.State != "running" || !status.ResumeReady || status.Configuration == nil {
		t.Fatalf("status: %+v", status)
	}
	preference, err := runtime.Preference()
	if err != nil || preference == nil || !preference.Enabled || preference.Binding != revision {
		t.Fatalf("preference: %+v %v", preference, err)
	}
	if err := SendFrame(filepath.Join(runtime.endpoint, "receiver.sock"), receiverPayload(path), time.Second); err != nil {
		t.Fatalf("frame: %v", err)
	}
	status = runtime.Status()
	if status.Received != 1 || status.LastReceivedMS == nil {
		t.Fatalf("counters: %+v", status)
	}
	if err := runtime.Pause(); err != nil {
		t.Fatalf("pause: %v", err)
	}
	status = runtime.Status()
	if status.State != "paused" || runtime.store.Enabled() {
		t.Fatalf("paused state: %+v", status)
	}
	preference, err = runtime.Preference()
	if err != nil || preference == nil || preference.Enabled {
		t.Fatalf("paused preference: %+v %v", preference, err)
	}
}

func TestRuntimeExposesNoCaptureUnlessItIsEnabled(t *testing.T) {
	runtime, _ := newRuntimeFixture(t)
	if captures := runtime.Captures(); captures != nil {
		t.Fatal("a paused runtime exposed a capture cache")
	}
	if !runtime.store.Enabled() {
		// Enable the store directly: the point of this test is the runtime
		// gate, not the receiver lifecycle.
		if err := runtime.store.Enable(runtime.roots); err != nil {
			t.Fatal(err)
		}
	}
	runtime.store.Disable()
	if captures := runtime.Captures(); captures != nil {
		t.Fatal("a disabled capture cache was still exposed")
	}
}

func TestRuntimeResumeSavedRefusesChangedConfiguration(t *testing.T) {
	runtime, _ := newRuntimeFixture(t)
	revision := enableFixture(t, runtime)
	if err := runtime.Resume(revision); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Pause(); err != nil {
		t.Fatal(err)
	}
	preference := Preference{SchemaVersion: 1, Enabled: true, Binding: revision}
	body, _ := json.Marshal(preference)
	if err := atomicWrite(runtime.preferencePath(), body); err != nil {
		t.Fatal(err)
	}
	observed, err := runtime.config.Observe()
	if err != nil {
		t.Fatal(err)
	}
	preview, err := runtime.config.Preview(ActionDisable, observed.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.config.Apply(preview.PlanID); err != nil {
		t.Fatal(err)
	}
	if err := runtime.ResumeSaved(); err != nil {
		t.Fatalf("resume saved: %v", err)
	}
	if status := runtime.Status(); status.State != "changed" {
		t.Fatalf("changed state: %+v", status)
	}
}

// The other half of the runtime gate: once capture is enabled, Captures() must
// actually hand back the store. Only the two "must not expose" directions were
// asserted, so making Captures return nil unconditionally left the package green --
// capture would have been silently dead while every test agreed the gate was tight.
func TestRuntimeExposesTheCaptureOnceItIsEnabled(t *testing.T) {
	runtime, _ := newRuntimeFixture(t)
	if !runtime.store.Enabled() {
		if err := runtime.store.Enable(runtime.roots); err != nil {
			t.Fatalf("enable: %v", err)
		}
	}
	captures := runtime.Captures()
	if captures == nil {
		t.Fatal("an enabled runtime must expose its capture cache")
	}
	if captures != runtime.store {
		t.Fatal("the exposed cache must be the runtime's own store, not a copy")
	}
	// And the gate has to close again: disabling the store after exposure stops it.
	runtime.store.Disable()
	if again := runtime.Captures(); again != nil {
		t.Fatal("a disabled cache must stop being exposed")
	}
}
