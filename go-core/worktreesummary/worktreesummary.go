// Package worktreesummary produces a bounded, deterministic branch diff summary
// for a pull request. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/worktree_summary.rs.
//
// Three things a change summary tends to get wrong, pinned here:
//  1. Silent truncation. Over the limit it refuses and says so, rather than
//     producing a partial summary that looks complete.
//  2. Treating binary files as text. numstat reports "-" for binary; counting
//     that as zero lines would make the summary lie, so they are listed apart.
//  3. Unstable order. The same branch must summarise the same way twice.
package worktreesummary

import (
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"agentisland.local/core/gitworktree"
)

// SummaryRefusal is a fixed refusal code (empty string means accepted).
type SummaryRefusal string

const (
	RefusalBaseNotAncestor SummaryRefusal = "summary_base_not_ancestor"
	RefusalNoChanges       SummaryRefusal = "summary_no_changes"
	RefusalTooLarge        SummaryRefusal = "summary_too_large"
	RefusalTooManyCommits  SummaryRefusal = "summary_too_many_commits"
	RefusalUnsafeRef       SummaryRefusal = "summary_unsafe_ref"
	RefusalGitFailed       SummaryRefusal = "summary_git_failed"
)

// SummaryLimits are explicit limits: over the limit is refused, never scaled.
type SummaryLimits struct {
	MaxFiles      int
	MaxCommits    int
	MaxTotalLines uint64
}

// DefaultLimits returns 200 files, 100 commits, 20,000 changed lines.
func DefaultLimits() SummaryLimits {
	return SummaryLimits{MaxFiles: 200, MaxCommits: 100, MaxTotalLines: 20000}
}

// FileChange is one file's change.
type FileChange struct {
	Path    string
	Added   uint64
	Removed uint64
	// Binary marks a binary file; Added/Removed stay zero and must be told apart
	// from "no change".
	Binary bool
}

// BranchSummary is a counted (not estimated) summary.
type BranchSummary struct {
	Commits     []string
	Files       []FileChange
	Added       uint64
	Removed     uint64
	BinaryFiles int
}

func git(repo string, args ...string) (bool, string) {
	full := append([]string{"-c", "core.hooksPath=/dev/null"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = repo
	out, err := cmd.Output()
	if err != nil {
		if _, ok := err.(*exec.ExitError); ok {
			return false, string(out)
		}
		return false, ""
	}
	return true, string(out)
}

// orderFiles sorts by path so the same branch summarises identically twice.
// git's numstat is already path-sorted in practice; the rule must still be ours,
// not the underlying tool's.
func orderFiles(files []FileChange) {
	sort.SliceStable(files, func(i, j int) bool { return files[i].Path < files[j].Path })
}

// Summarize produces the change summary of base..head.
//
// Order: validate refs → base is an ancestor of head → count commits → count
// files and lines → apply limits. Limits are checked after counting: count
// first, then decide to refuse.
func Summarize(repo, base, head string, limits SummaryLimits) (BranchSummary, SummaryRefusal) {
	if !gitworktree.RefIsSafe(base) || !gitworktree.RefIsSafe(head) {
		return BranchSummary{}, RefusalUnsafeRef
	}
	ancestorOK, _ := git(repo, "merge-base", "--is-ancestor", base, head)
	if !ancestorOK {
		return BranchSummary{}, RefusalBaseNotAncestor
	}

	commitsOK, commitsOut := git(repo, "rev-list", "--no-merges", base+".."+head)
	if !commitsOK {
		return BranchSummary{}, RefusalGitFailed
	}
	var commits []string
	for _, line := range strings.Split(commitsOut, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			commits = append(commits, line)
		}
	}
	if len(commits) == 0 {
		return BranchSummary{}, RefusalNoChanges
	}
	if len(commits) > limits.MaxCommits {
		return BranchSummary{}, RefusalTooManyCommits
	}

	filesOK, numstat := git(repo, "diff", "--numstat", base, head)
	if !filesOK {
		return BranchSummary{}, RefusalGitFailed
	}
	files := make([]FileChange, 0)
	var added, removed uint64
	binaryFiles := 0
	for _, line := range strings.Split(numstat, "\n") {
		line = strings.TrimRight(line, "\r\n")
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		add, del, path := parts[0], parts[1], parts[2]
		if path == "" {
			continue
		}
		binary := add == "-" || del == "-"
		if binary {
			binaryFiles++
			files = append(files, FileChange{Path: path, Binary: true})
			continue
		}
		a, errA := strconv.ParseUint(add, 10, 64)
		d, errD := strconv.ParseUint(del, 10, 64)
		if errA != nil || errD != nil {
			return BranchSummary{}, RefusalGitFailed
		}
		added += a
		removed += d
		files = append(files, FileChange{Path: path, Added: a, Removed: d})
	}
	orderFiles(files)

	total := added + removed
	if total < added {
		total = ^uint64(0)
	}
	if len(files) > limits.MaxFiles || total > limits.MaxTotalLines {
		return BranchSummary{}, RefusalTooLarge
	}

	return BranchSummary{Commits: commits, Files: files, Added: added, Removed: removed, BinaryFiles: binaryFiles}, ""
}
