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
			t.Fatal("a matrix row must be named")
		}
		// A name identifies one cell. Two rows with the same name are one cell
		// written twice, and whichever comes second silently decides what the
		// matrix claims. The check was declared as a `seen` map and never wired
		// up: it was only assigned inside the empty-name branch, which returns
		// immediately, so a duplicated row passed. Appending a copy of the
		// "skills shared root" row kept this package green.
		if seen[row.Name] {
			t.Fatalf("the matrix declares %q twice", row.Name)
		}
		seen[row.Name] = true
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
		// The file that declares the matrix is skipped. Its rows contain the
		// anchor and absence strings themselves, so including it would let every
		// row satisfy its own check: the gate would be reading its own claim as
		// the evidence for the claim.
		// Both the declaration and its test are skipped. The test quotes the
		// declaring strings in its own assertions, so leaving it in would
		// reproduce the same self-satisfying case one level down.
		base := filepath.Base(path)
		if base == "extmatrix.go" || base == "extmatrix_test.go" {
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

// TestExtensionCorpusExcludesTheDeclaration pins the exclusion that makes every
// other row meaningful.
//
// The matrix file contains the anchor and absence strings it declares. Leaving
// it in the corpus would let each row satisfy its own check, so the gate would
// report success no matter what the rest of the source says. The exclusion is
// part of the gate, not a convenience, and it is asserted here so a later
// refactor cannot quietly drop it.
func TestExtensionCorpusExcludesTheDeclaration(t *testing.T) {
	root := filepath.Join("..", "..", "go-core")
	if override := os.Getenv("AGENTISLAND_EXTMATRIX_ROOT"); override != "" {
		root = override
	}
	corpus, files, err := goSourceCorpus(root)
	if err != nil {
		t.Fatalf("the corpus must build: %v", err)
	}
	if files == 0 {
		t.Fatal("the corpus is empty")
	}
	// The probe names a string that exists only in the declaration file. If the
	// exclusion held, the corpus cannot contain it.
	if strings.Contains(corpus, "ExtensionMatrix is the declared matrix") {
		t.Fatal("the corpus contains the matrix declaration; the exclusion is broken")
	}
}
