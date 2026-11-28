package layoutnative

import "testing"

func TestEnumerateReadsDisplaysAndToolWindows(t *testing.T) {
	if !Trusted() {
		t.Skip("accessibility permission not granted")
	}
	if sessionLocked() {
		t.Skip("macOS session is locked; CoreGraphics reports no active displays")
	}
	probe, err := Enumerate(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(probe.Displays) == 0 {
		t.Fatal("no displays")
	}
	for _, window := range probe.Windows {
		if window.WindowID == "" || window.AgentID == "" || !window.Rect.Valid() {
			t.Fatalf("candidate: %+v", window)
		}
	}
	t.Logf("displays=%d windows=%d warnings=%d", len(probe.Displays), len(probe.Windows), len(probe.Warnings))
}

func TestAXReadsTopWindowTitles(t *testing.T) {
	if !Trusted() {
		t.Skip("accessibility permission not granted")
	}
	pid := topWindowPid()
	if pid <= 0 {
		t.Skip("no on-screen window")
	}
	titles := windowTitlesForPID(pid)
	if len(titles) == 0 {
		t.Skip("top window process exposes no accessibility windows")
	}
	t.Logf("pid=%d titles=%d first=%q", pid, len(titles), titles[0])
}
