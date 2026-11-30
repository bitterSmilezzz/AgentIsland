package gitworktree

import (
	"errors"
	"strings"
)

// Name limits. They are product limits, not git's own: a branch name also
// travels into a URL, a log line and a PR payload, where a shorter bound keeps
// the value readable in each.
const (
	MaxBranchLen = 128
	MaxRefLen    = 200
	MaxTaskIDLen = 64
)

var (
	// ErrUnsafeBranch means the branch name could be read as something other
	// than a name. A name starting with "-" is an option to git, not a branch:
	// that is argument injection, not style.
	ErrUnsafeBranch = errors.New("gitworktree: unsafe_branch")
	// ErrUnsafeRef means a ref used as a revision is not acceptable.
	ErrUnsafeRef = errors.New("gitworktree: unsafe_ref")
)

// BranchIsSafe reports whether a branch name may be used.
//
// There is exactly one implementation of this rule on purpose. The archived
// implementation had three copies (`worktree_remote` allowed "+",
// `worktree_pull_request` did not, and the summary allowed a longer ref), so
// `task/a+b` could be pushed and then fail to build a PR payload. Two modules
// disagreeing about one name do not produce an error; they produce a caller who
// is refused in one place and accepted in another.
//
// The allowed symbols are `-` `_` `.` `/` `+`. It is a whitelist because a
// blacklist of separators cannot be complete across Unicode, and every byte of
// a branch name ends up in a command line, a path and a URL.
func BranchIsSafe(name string) bool {
	if name == "" || len(name) > MaxBranchLen {
		return false
	}
	if strings.HasPrefix(name, "-") || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") {
		return false
	}
	if strings.Contains(name, "..") || strings.Contains(name, "//") || strings.HasSuffix(name, ".") {
		return false
	}
	if name == "HEAD" {
		return false
	}
	for _, component := range strings.Split(name, "/") {
		if strings.HasPrefix(component, ".") || strings.HasSuffix(component, ".lock") {
			return false
		}
	}
	for i := 0; i < len(name); i++ {
		b := name[i]
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' {
			continue
		}
		switch b {
		case '-', '_', '.', '/', '+':
			continue
		}
		return false
	}
	return true
}

// RefIsSafe reports whether a value may be used as a single revision.
//
// It is wider than BranchIsSafe because a revision may legitimately be a
// expression such as `HEAD~3`; it still refuses a leading "-", and `..` because
// a range is not one revision and must not be smuggled in as one.
func RefIsSafe(name string) bool {
	if name == "" || len(name) > MaxRefLen {
		return false
	}
	if strings.HasPrefix(name, "-") || strings.Contains(name, "..") {
		return false
	}
	for i := 0; i < len(name); i++ {
		b := name[i]
		if b < 0x20 || b == 0x7f {
			return false
		}
	}
	return true
}

// TaskIDIsSafe reports whether a task id may be used as a directory name. The id
// becomes a path component, so it is narrower than a branch name: only letters,
// digits, `-` and `_`, and it must not start with a dot.
func TaskIDIsSafe(id string) bool {
	if id == "" || len(id) > MaxTaskIDLen || strings.HasPrefix(id, ".") {
		return false
	}
	for i := 0; i < len(id); i++ {
		b := id[i]
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-' || b == '_' {
			continue
		}
		return false
	}
	return true
}
