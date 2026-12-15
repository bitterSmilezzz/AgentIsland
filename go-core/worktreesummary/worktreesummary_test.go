package worktreesummary

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func runGit(t *testing.T, repo string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = repo
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@invalid",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@invalid",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

type repo struct{ dir string }

func newRepo(t *testing.T) *repo {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r := &repo{dir: dir}
	r.git(t, "init", "-q", "-b", "main")
	r.git(t, "config", "core.autocrlf", "false")
	r.commit(t, "seed.txt", "base\n", "seed")
	return r
}

func (r *repo) git(t *testing.T, args ...string) string {
	t.Helper()
	return runGit(t, r.dir, args...)
}

func (r *repo) commit(t *testing.T, file, body, message string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.dir, file), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	r.git(t, "add", file)
	r.git(t, "commit", "--quiet", "-m", message)
}

func (r *repo) head(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(r.git(t, "rev-parse", "HEAD"))
}

func TestSummaryRejectsRangeExpressionsBeforeReadingGitState(t *testing.T) {
	repo := newRepo(t)
	for _, pair := range [][2]string{{"main..HEAD", "HEAD"}, {"main", "HEAD...main"}} {
		if _, r := Summarize(repo.dir, pair[0], pair[1], DefaultLimits()); r != RefusalUnsafeRef {
			t.Fatalf("range input reached git: %q / %q -> %q", pair[0], pair[1], r)
		}
	}
}

func TestASmallBranchSummarisesCommitsFilesAndLines(t *testing.T) {
	repo := newRepo(t)
	base := repo.head(t)
	repo.git(t, "checkout", "--quiet", "-b", "task-1")
	repo.commit(t, "a.txt", "one\ntwo\n", "add a")
	repo.commit(t, "b.txt", "three\n", "add b")
	head := repo.head(t)

	s, refusal := Summarize(repo.dir, base, head, DefaultLimits())
	if refusal != "" {
		t.Fatalf("refusal %q", refusal)
	}
	if len(s.Commits) != 2 || len(s.Files) != 2 || s.Added != 3 || s.Removed != 0 || s.BinaryFiles != 0 {
		t.Fatalf("unexpected summary: %+v", s)
	}
}

func TestTheSummaryIsDeterministicallyOrderedByPath(t *testing.T) {
	repo := newRepo(t)
	base := repo.head(t)
	repo.git(t, "checkout", "--quiet", "-b", "task-1")
	repo.commit(t, "z.txt", "z\n", "add z")
	repo.commit(t, "a.txt", "a\n", "add a")
	head := repo.head(t)
	first, _ := Summarize(repo.dir, base, head, DefaultLimits())
	second, _ := Summarize(repo.dir, base, head, DefaultLimits())
	if len(first.Files) != len(second.Files) {
		t.Fatal("different lengths")
	}
	for i := range first.Files {
		if first.Files[i] != second.Files[i] {
			t.Fatalf("summary order not stable: %+v vs %+v", first.Files, second.Files)
		}
	}
	paths := make([]string, len(first.Files))
	for i, f := range first.Files {
		paths[i] = f.Path
	}
	sorted := append([]string(nil), paths...)
	sort.Strings(sorted)
	for i := range paths {
		if paths[i] != sorted[i] {
			t.Fatalf("paths not sorted: %v", paths)
		}
	}
}

func TestABinaryFileIsCountedAsBinaryNotAsZeroLines(t *testing.T) {
	repo := newRepo(t)
	base := repo.head(t)
	repo.git(t, "checkout", "--quiet", "-b", "task-1")
	if err := os.WriteFile(filepath.Join(repo.dir, "blob.bin"), []byte{0, 1, 2, 0, 255, 13, 10}, 0o644); err != nil {
		t.Fatal(err)
	}
	repo.git(t, "add", "blob.bin")
	repo.git(t, "commit", "--quiet", "-m", "add binary")
	head := repo.head(t)

	s, refusal := Summarize(repo.dir, base, head, DefaultLimits())
	if refusal != "" {
		t.Fatalf("refusal %q", refusal)
	}
	found := false
	for _, f := range s.Files {
		if f.Path == "blob.bin" {
			found = true
			if !f.Binary || f.Added != 0 {
				t.Fatalf("binary file: %+v", f)
			}
		}
	}
	if !found || s.BinaryFiles != 1 {
		t.Fatalf("binary not listed: %+v", s)
	}
}

func TestAnEmptyRangeIsRefusedRatherThanSummarisedAsZero(t *testing.T) {
	repo := newRepo(t)
	head := repo.head(t)
	if _, r := Summarize(repo.dir, head, head, DefaultLimits()); r != RefusalNoChanges {
		t.Fatalf("empty range: %q", r)
	}
}

func TestABaseThatIsNotAnAncestorIsRefused(t *testing.T) {
	repo := newRepo(t)
	repo.git(t, "checkout", "--quiet", "-b", "task-1")
	repo.commit(t, "a.txt", "a\n", "add a")
	task := repo.head(t)
	repo.git(t, "checkout", "--quiet", "main")
	repo.commit(t, "b.txt", "b\n", "add b")
	main := repo.head(t)
	if _, r := Summarize(repo.dir, task, main, DefaultLimits()); r != RefusalBaseNotAncestor {
		t.Fatalf("diverged base must be refused: %q", r)
	}
}

func TestExceedingTheLimitsIsRefusedInsteadOfSilentlyTruncated(t *testing.T) {
	repo := newRepo(t)
	base := repo.head(t)
	repo.git(t, "checkout", "--quiet", "-b", "task-1")
	repo.commit(t, "a.txt", "one\n", "add a")
	repo.commit(t, "b.txt", "two\n", "add b")
	head := repo.head(t)
	strict := SummaryLimits{MaxFiles: 1, MaxCommits: 100, MaxTotalLines: 20000}
	if _, r := Summarize(repo.dir, base, head, strict); r != RefusalTooLarge {
		t.Fatalf("over file limit: %q", r)
	}
	commitStrict := SummaryLimits{MaxFiles: 200, MaxCommits: 1, MaxTotalLines: 20000}
	if _, r := Summarize(repo.dir, base, head, commitStrict); r != RefusalTooManyCommits {
		t.Fatalf("over commit limit: %q", r)
	}
	lineStrict := SummaryLimits{MaxFiles: 200, MaxCommits: 100, MaxTotalLines: 1}
	if _, r := Summarize(repo.dir, base, head, lineStrict); r != RefusalTooLarge {
		t.Fatalf("over line limit: %q", r)
	}
}

func TestOrderFilesPutsPathsInAStableOrder(t *testing.T) {
	files := []FileChange{
		{Path: "z.txt", Added: 1},
		{Path: "a/b.txt", Added: 2},
		{Path: "a.txt", Added: 3},
	}
	orderFiles(files)
	got := []string{files[0].Path, files[1].Path, files[2].Path}
	want := []string{"a.txt", "a/b.txt", "z.txt"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}

func TestSummaryRefusalStringsAreDistinct(t *testing.T) {
	all := []SummaryRefusal{RefusalBaseNotAncestor, RefusalNoChanges, RefusalTooLarge, RefusalTooManyCommits, RefusalUnsafeRef, RefusalGitFailed}
	seen := map[SummaryRefusal]bool{}
	for _, r := range all {
		if r == "" || seen[r] {
			t.Fatalf("duplicate or empty refusal: %q", r)
		}
		seen[r] = true
	}
}
