package gatewaylock

import (
	"path/filepath"
	"testing"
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
