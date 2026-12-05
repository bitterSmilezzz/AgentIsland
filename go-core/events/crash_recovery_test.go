package events

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// crashWriterEnv marks the child process this test starts. Without it the same
// binary would run the test suite again instead of acting as a killed writer.
const crashWriterEnv = "AGENTISLAND_NOTIFY_CRASH_WRITER"
const crashLedgerEnv = "AGENTISLAND_NOTIFY_CRASH_LEDGER"

// TestMain lets this binary act as the crashed writer before any test runs.
//
// The graceful path (ClosePersistence) is covered elsewhere; what is missing for
// NOT-01 is the process that never gets to run it. Killing a real child is the
// only way to observe that, and a test cannot kill itself and then continue.
func TestMain(m *testing.M) {
	if path := os.Getenv(crashWriterEnv); path != "" {
		os.Exit(runCrashWriter(path))
	}
	os.Exit(m.Run())
}

// runCrashWriter enqueues and publishes a fixed batch, announces itself, then
// blocks forever. It deliberately never closes persistence: the parent kills it
// mid-run, so the ledger it leaves behind is whatever its last publish put on
// disk — the state a crash actually produces.
func runCrashWriter(path string) int {
	queue := NewQueue()
	if err := queue.EnablePersistence(path); err != nil {
		fmt.Fprint(os.Stderr, "crash writer: ", err, "\n")
		return 2
	}
	for index := 0; index < 5; index++ {
		if err := queue.Push(Event{
			ID:        fmt.Sprintf("crash-%02d", index),
			AgentID:   "codex",
			EventType: "completed",
			Timestamp: int64(index),
		}); err != nil {
			fmt.Fprint(os.Stderr, "crash writer: push: ", err, "\n")
			return 3
		}
	}
	if !queue.FlushPersistence(5 * time.Second) {
		fmt.Fprint(os.Stderr, "crash writer: flush did not complete\n")
		return 4
	}
	// Published and durable. Now wait to be killed rather than closing cleanly.
	// A bare select{} would panic instead: once the persistence worker has stopped
	// there is nothing left to run, and Go turns a run with every goroutine asleep
	// into a fatal deadlock — the child would die on its own, and the parent would
	// never observe the kill it is supposed to test.
	fmt.Fprint(os.Stdout, "ready\n")
	<-time.After(60 * time.Second)
	// Unreachable in practice: the parent kills this process long before the
	// wait expires. It exists so the wait is not a bare select that panics.
	return 0
}

// TestQueueRecoversFromAProcessThatWasKilled is the process-level half of NOT-01.
//
// The existing cases reopen a ledger inside one test process, which only proves
// the reader. This starts a child, lets it publish, kills it without letting it
// close, and then opens the same file in this process. Two things must hold: the
// ledger is readable (writeLedger publishes by rename, so a kill cannot leave a
// torn file), and the events the child published come back with their identities
// intact — no duplicates, no silently dropped events.
func TestQueueRecoversFromAProcessThatWasKilled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "crash-ledger.json")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(executable, "-test.run=^TestQueueRecoversFromAProcessThatWasKilled$")
	command.Env = append(os.Environ(), crashWriterEnv+"="+path, crashLedgerEnv+"="+path, "GORACE=atexit_sleep_ms=0")
	output, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	command.Stderr = os.Stderr
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	// Wait for the child to say it published, bounded: a child that never reaches
	// the publish would otherwise hang until the package timeout and read as an
	// infrastructure failure instead of a product one.
	ready := make(chan string, 1)
	go func() {
		reader := bufio.NewReader(output)
		line, _ := reader.ReadString(byte(10))
		ready <- line
	}()
	select {
	case line := <-ready:
		if line != "ready\n" {
			_ = command.Process.Kill()
			_ = command.Wait()
			t.Fatalf("crash writer never announced a published ledger: %q", line)
		}
	case <-time.After(30 * time.Second):
		_ = command.Process.Kill()
		_ = command.Wait()
		t.Fatal("crash writer did not publish within 30s")
	}
	// Kill without a clean shutdown: this is the state the requirement names.
	if err := command.Process.Kill(); err != nil {
		t.Fatalf("kill crash writer: %v", err)
	}
	_ = command.Wait()

	recovered := NewQueue()
	if err := recovered.EnablePersistence(path); err != nil {
		t.Fatalf("a ledger published by a killed process was refused: %v", err)
	}
	defer recovered.ClosePersistence(2 * time.Second)
	if restored := recovered.RestoredCount(); restored != 5 {
		t.Fatalf("restored %d events from the killed process, want 5", restored)
	}
	// The head is the first event, and the rest are pending: a recovery that
	// restored identities without bodies would pass the count above.
	head := recovered.Head()
	if head == nil || head.ID != "crash-00" {
		t.Fatalf("recovered head = %+v, want crash-00", head)
	}
	if pending := recovered.PendingCount(); pending != 4 {
		t.Fatalf("recovered pending = %d, want 4", pending)
	}
	// A second reopen must not double-count: identities come back with the bodies.
	again := NewQueue()
	if err := again.EnablePersistence(path); err != nil {
		t.Fatalf("second reopen refused: %v", err)
	}
	defer again.ClosePersistence(2 * time.Second)
	if restored := again.RestoredCount(); restored != 5 {
		t.Fatalf("second reopen restored %d events, want 5", restored)
	}
	status := again.PersistenceStatus()
	if status.Blocked || !status.Healthy || status.Error != "" {
		t.Fatalf("recovered persistence degraded: %+v", status)
	}
	stats := again.Stats()
	if stats.Conflicts != 0 {
		t.Fatalf("recovered identities conflicted: %+v", stats)
	}
}
