package gatewaylock

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExclusiveAcquire(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.lock")
	first, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Acquire(path)
	if err == nil {
		second.Release()
		first.Release()
		t.Fatal("second instance must be rejected")
	}
	if err := first.Release(); err != nil {
		t.Fatal(err)
	}
	third, err := Acquire(path)
	if err != nil {
		t.Fatalf("lock must be reusable after release: %v", err)
	}
	if err := third.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestExclusiveAcquireAcrossProcesses(t *testing.T) {
	const pathEnv = "AGENTISLAND_TEST_GATEWAY_LOCK_PATH"
	const busyEnv = "AGENTISLAND_TEST_GATEWAY_LOCK_BUSY"
	if path := os.Getenv(pathEnv); path != "" {
		lock, err := Acquire(path)
		if os.Getenv(busyEnv) == "1" {
			if err == nil {
				lock.Release()
				t.Fatal("a second process acquired the held lock")
			}
			if !strings.Contains(err.Error(), "another serve instance holds") {
				t.Fatalf("expected lock contention, got %v", err)
			}
			return
		}
		if err != nil {
			t.Fatalf("a second process could not acquire the released lock: %v", err)
		}
		if err := lock.Release(); err != nil {
			t.Fatal(err)
		}
		return
	}

	path := filepath.Join(t.TempDir(), "gateway.lock")
	lock, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	assertChild := func(busy string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		command := exec.CommandContext(ctx, executable, "-test.run=^TestExclusiveAcquireAcrossProcesses$")
		command.Env = append(os.Environ(), pathEnv+"="+path, busyEnv+"="+busy, "GORACE=atexit_sleep_ms=0")
		output, err := command.CombinedOutput()
		if ctx.Err() != nil {
			t.Fatalf("lock probe waited for the held lock instead of failing immediately: %s", output)
		}
		if err != nil {
			t.Fatalf("lock probe failed: %v\n%s", err, output)
		}
	}
	assertChild("1")
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	assertChild("0")
}
