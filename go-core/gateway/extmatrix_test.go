package gateway

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestExtensionMatrixMatchesTheSource is the checker the retired
// scripts/test-extension-matrix.py used to be. Both directions matter:
//
//   - a cell that claims management must have an anchor in the source, or the
//     document promises a feature nobody implemented;
//   - a cell that claims no management must not contain its absent string, or
//     the document hides a feature that does exist.
//
// Checking only the first direction would leave the second free: a document
// that says "not supported" about something already supported is worse than a
// missing feature, because it stops anyone from looking.
func TestExtensionMatrixMatchesTheSource(t *testing.T) {
	root := filepath.Join("..", "..", "go-core")
	if override := os.Getenv("AGENTISLAND_EXTMATRIX_ROOT"); override != "" {
		root = override
	}
	corpus, files, err := goSourceCorpus(root)
	if err != nil {
		t.Fatalf("the source scan must complete: %v", err)
	}
	if files == 0 {
		t.Fatal("the scan found no Go files; an empty scan proves nothing")
	}
	rows := ExtensionMatrix()
	if len(rows) == 0 {
		t.Fatal("an empty matrix checks nothing")
	}
	seen := map[string]bool{}
	for _, row := range rows {
		if row.Name == "" {
			if !seen[row.Name] {
				seen[row.Name] = true
			}
			t.Fatal("a matrix row must be named")
		}
		if row.Managed {
			if row.Anchor == "" {
				t.Errorf("%s claims management without an anchor to look for", row.Name)
				continue
			}
			scoped := corpus
			if row.Scope != "" {
				var scopedErr error
				var scopedFiles int
				scoped, scopedFiles, scopedErr = goSourceCorpus(filepath.Join(root, row.Scope))
				if scopedErr != nil {
					t.Errorf("%s: the scoped scan must complete: %v", row.Name, scopedErr)
					continue
				}
				if scopedFiles == 0 {
					t.Errorf("%s: the scoped scan of %q found no Go files", row.Name, row.Scope)
					continue
				}
			}
			if !strings.Contains(scoped, row.Anchor) {
				t.Errorf("%s claims management but the source has no %q", row.Name, row.Anchor)
			}
			continue
		}
		if row.Absence == "" {
			t.Errorf("%s claims no management without a string that would prove otherwise", row.Name)
			continue
		}
		scanned := corpus
		if row.Scope != "" {
			scoped, scopedFiles, scopedErr := goSourceCorpus(filepath.Join(root, row.Scope))
			if scopedErr != nil {
				t.Errorf("%s: the scoped scan must complete: %v", row.Name, scopedErr)
				continue
			}
			if scopedFiles == 0 {
				t.Errorf("%s: the scoped scan of %q found no Go files", row.Name, row.Scope)
				continue
			}
			scanned = scoped
		}
		if strings.Contains(scanned, row.Absence) {
			t.Errorf("%s claims no management but the source contains %q", row.Name, row.Absence)
		}
	}
}

// goSourceCorpus concatenates every Go source file under root and counts them.
//
// A non-test corpus is deliberate part of the answer for some rows: "does this
// repository write that config" is about production code, and a fixture named
// after a file is not a management anchor. Both are returned so the caller can
// decide, but the matrix rows above were chosen against the whole corpus with
// the absent strings picked to be unambiguous.
func goSourceCorpus(root string) (string, int, error) {
	var buffer strings.Builder
	files := 0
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
		files++
		buffer.Write(contents)
		buffer.WriteString("\n")
		return nil
	})
	return buffer.String(), files, err
}
