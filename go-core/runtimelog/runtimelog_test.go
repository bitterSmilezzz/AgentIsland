package runtimelog

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestDefaultLoggerNeitherCreatesAppendsNorTruncatesFiles(t *testing.T) {
	dir := t.TempDir()
	logger := New()
	path := filepath.Join(dir, "agentisland-tauri.log")
	logger.Write("synthetic early diagnostic")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("default logger must not create the file: %v", err)
	}
	for _, content := range [][]byte{[]byte("synthetic user log\n"), bytes.Repeat([]byte("x"), 2_097_153)} {
		if err := os.WriteFile(path, content, 0o644); err != nil {
			t.Fatal(err)
		}
		logger.Write("synthetic probe diagnostic")
		got, _ := os.ReadFile(path)
		if !bytes.Equal(got, content) {
			t.Fatalf("default logger must not append or truncate: len %d vs %d", len(got), len(content))
		}
	}
	if logger.Destination() != "" {
		t.Fatalf("destination should stay empty: %q", logger.Destination())
	}
	if _, err := os.Stat("agentisland-tauri.log"); !os.IsNotExist(err) {
		t.Fatalf("default logger must not create a relative-path log in the cwd: %v", err)
	}
}

func TestOrdinaryGUIAppendsAndKeepsTheLogCap(t *testing.T) {
	dir := t.TempDir()
	logger := New()
	logger.EnableGUIIn(dir, false, 42)
	path := filepath.Join(dir, "agentisland-tauri.log")
	if err := os.WriteFile(path, []byte("existing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	logger.Write("first diagnostic")
	got, _ := os.ReadFile(path)
	if string(got) != "existing\nfirst diagnostic\n" {
		t.Fatalf("append: %q", got)
	}
	// Oversized file is emptied and prefixed with a notice line.
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), 2_097_153), 0o644); err != nil {
		t.Fatal(err)
	}
	logger.Write("after cap")
	text, _ := os.ReadFile(path)
	s := string(text)
	if !strings.HasPrefix(s, "[run] 上一份日志 2097153 字节") {
		t.Fatalf("notice prefix missing: %q", s[:80])
	}
	if !strings.HasSuffix(s, "after cap\n") {
		t.Fatalf("new line missing: %q", s)
	}
	if len(text) >= 1024 {
		t.Fatalf("log not truncated to a small size: %d", len(text))
	}
}

func TestIsolatedGUIBuildsPrefixAndKeepsItsOwnDestination(t *testing.T) {
	dir := t.TempDir()
	logger := New()
	user := filepath.Join(dir, "agentisland-tauri.log")
	if err := os.WriteFile(user, []byte("user log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	logger.EnableGUIIn(dir, true, 42)
	logger.Write("smoke diagnostic")
	logger.EnableGUIIn(dir, false, 43)
	logger.Write("second diagnostic")
	got, _ := os.ReadFile(user)
	if string(got) != "user log\n" {
		t.Fatalf("user log modified: %q", got)
	}
	isolated, err := os.ReadFile(filepath.Join(dir, "agentisland-test-42.log"))
	if err != nil {
		t.Fatal(err)
	}
	if string(isolated) != "smoke diagnostic\nsecond diagnostic\n" {
		t.Fatalf("isolated log: %q", isolated)
	}
}

func TestAProbeWorkerDoesNotNeedItsOwnSuppressionFlag(t *testing.T) {
	logger := New()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		logger.Write("worker diagnostic")
	}()
	wg.Wait()
	if logger.Destination() != "" {
		t.Fatalf("worker must not enable logging: %q", logger.Destination())
	}
}

func TestTruncateLogIfOversizedBoundary(t *testing.T) {
	dir := t.TempDir()
	small := filepath.Join(dir, "small.log")
	os.WriteFile(small, bytes.Repeat([]byte("a"), int(LogCapBytes)), 0o644)
	if got := TruncateLogIfOversized(small); got != nil {
		t.Fatalf("exactly the cap must not truncate: %v", *got)
	}
	big := filepath.Join(dir, "big.log")
	os.WriteFile(big, bytes.Repeat([]byte("a"), int(LogCapBytes)+1), 0o644)
	got := TruncateLogIfOversized(big)
	if got == nil || *got != LogCapBytes+1 {
		t.Fatalf("over the cap must truncate and report size: %v", got)
	}
	if info, _ := os.Stat(big); info.Size() != 0 {
		t.Fatalf("file not emptied: %d", info.Size())
	}
}
