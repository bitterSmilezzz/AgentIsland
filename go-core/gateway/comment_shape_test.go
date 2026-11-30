package gateway

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoCommentCarriesEscapedNewlines pins a real corruption this repository
// shipped: a comment written by a tool that escaped newlines collapsed a whole
// paragraph — and a duplicate function definition with it — into one 490
// character comment line. The file still compiled, so nothing failed: the
// duplicate definition lived inside the comment, invisible to a reader and to
// a formatter.
func TestNoCommentCarriesEscapedNewlines(t *testing.T) {
	// The test runs with its own package directory as the working directory, so
	// the repository root is two levels up and the module root is its go-core.
	//
	// The root is overridable because this gate reads the filesystem, not the
	// compiler inputs: an overlay replaces what is built, not what os.ReadFile
	// sees, so proving the gate can fail requires pointing it at a tree that
	// really holds the corruption. The default is the repository itself.
	root := filepath.Join("..", "..", "go-core")
	if override := os.Getenv("AGENTISLAND_COMMENT_SCAN_ROOT"); override != "" {
		root = override
	}
	// The scan is over the repository own Go sources, so it must find files:
	// an empty scan is a broken scan, not a clean result.
	var scanned int
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		contents, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		scanned++

		// The rule is narrow on purpose: a comment may mention a backslash-n when
		// explaining an escape sequence; what it may not do is become one long line
		// holding many of them, because that shape only comes from a broken write.
		for index, line := range strings.Split(string(contents), "\n") {
			if index < 0 {
				continue
			}
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//") && len(trimmed) > 200 && strings.Contains(trimmed, "\\n") {
				t.Errorf("%s:%d: a comment line holds escaped newlines; the file was written by a tool that mangled it", path, index+1)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("the scan must complete: %v", err)
	}
	if scanned == 0 {
		t.Fatal("the scan found no Go files; an empty scan proves nothing")
	}
}
