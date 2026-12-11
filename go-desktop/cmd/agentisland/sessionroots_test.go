//go:build darwin && cgo

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// GW-09 / SUP-01: which agents the orphan check may actually judge.
//
// A profile with no session roots yields ActivityUnknown, which never authorizes
// a kill -- that is the safe default, but it also means the root list is the list
// of agents the command can say anything about. Adding one is therefore a
// behavioural change, not bookkeeping, and each root must already be a path this
// build reads somewhere: either the sampler's own tokenRoots or the transcript
// probe that profile uses. A root invented only for the check would let a
// directory nobody else knows about protect a process from being called an orphan.

func TestSessionRootsArePathsThisBuildAlreadyReads(t *testing.T) {
	home := t.TempDir()
	// Pass the codex home explicitly: resolveHomes only derives it when it is
	// given a home to derive from, and the sampler stores exactly what it is handed.
	codexHome := filepath.Join(home, ".codex")
	roots := sessionRoots(codexHome, home)
	sampler := newProcessSampler(codexHome, home)
	probePaths := map[string][]string{
		"qoder":       {filepath.Join(home, ".qoder", "projects")},
		"dsh":         {filepath.Join(home, ".dsh", "sessions"), filepath.Join(home, ".dsh", "storages", "session_projcache", "sessions")},
		"antigravity": {filepath.Join(home, ".gemini", "antigravity", "brain")},
	}
	for id, dirs := range roots {
		known := append([]string{}, sampler.tokenRoots[id]...)
		known = append(known, probePaths[id]...)
		if len(known) == 0 {
			t.Fatalf("%s has session roots but no reader in this build", id)
		}
		for _, dir := range dirs {
			if !containsPath(known, dir) {
				t.Fatalf("%s: check root %q is not a path this build reads (%v)", id, dir, known)
			}
		}
	}
	// The agents that were the whole point of wiring this up must be present.
	for _, id := range []string{"codex", "claude", "qoder", "dsh", "antigravity", "dim", "zcode", "workbuddy"} {
		if _, ok := roots[id]; !ok {
			t.Fatalf("%s has no session root, so its processes can never be judged", id)
		}
	}
}

func TestSessionRootsAreEmptyWhenThereIsNoHomeAtAll(t *testing.T) {
	// resolveHomes already owns the "no --agent-home means the real home" default,
	// so an empty result here is the "no home could be resolved at all" case. What
	// matters is that it returns no roots rather than scanning "/": a session found
	// under the wrong directory would protect a process the operator never pointed
	// at.
	codex, agent := resolveHomes("", "", "")
	roots := sessionRoots(codex, agent)
	for id, dirs := range roots {
		for _, dir := range dirs {
			if dir == "/" || !filepath.IsAbs(dir) {
				t.Fatalf("%s: root %q is not a concrete absolute directory", id, dir)
			}
		}
	}
}

func TestCoveredAgentListNamesWhatWasObservedInAFixedOrder(t *testing.T) {
	roots := map[string][]string{"claude": {"a"}, "codex": {"b"}, "qoder": {"c"}}
	first := coveredAgentList(roots)
	if !strings.Contains(first, "claude") || !strings.Contains(first, "codex") || !strings.Contains(first, "qoder") {
		t.Fatalf("list does not name the observed agents: %s", first)
	}
	// The expected string is written out, not derived from the same map: computing
	// it by iterating `roots` again would make the case agree with whatever
	// order the implementation happened to produce, which is how a map-order bug
	// survives its own test.
	if want := "（claude、codex、qoder）"; first != want {
		t.Fatalf("list = %q, want %q", first, want)
	}
	// A second, differently built map must print the same sentence: the order is a
	// property of the ids, not of how the map was populated.
	other := map[string][]string{}
	for _, id := range []string{"qoder", "claude", "codex"} {
		other[id] = roots[id]
	}
	if second := coveredAgentList(other); second != first {
		t.Fatalf("the same ids printed differently: %q vs %q", first, second)
	}
}

func TestSessionRootsPointAtRealTranscriptLayouts(t *testing.T) {
	// A root that does not exist is skipped, so a wrong path silently becomes
	// "never observed". Pin the two layouts that are easy to get wrong: qoder keeps
	// sessions under projects/, antigravity under .gemini/antigravity/brain.
	home := t.TempDir()
	root := filepath.Join(home, ".qoder", "projects")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	roots := sessionRoots("", home)
	if got := roots["qoder"]; len(got) != 1 || got[0] != root {
		t.Fatalf("qoder root = %v, want %q", got, root)
	}
	if got := roots["antigravity"]; len(got) != 1 || got[0] != filepath.Join(home, ".gemini", "antigravity", "brain") {
		t.Fatalf("antigravity root = %v", got)
	}
}

func containsPath(paths []string, want string) bool {
	for _, path := range paths {
		if path == want {
			return true
		}
	}
	return false
}
