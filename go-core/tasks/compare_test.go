package tasks

import (
	"bytes"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestCompareMatchesTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/compare.json")
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	var document []struct {
		Name    string          `json:"name"`
		Compare ArtifactCompare `json:"compare"`
	}
	if err := json.Unmarshal(want, &document); err != nil {
		t.Fatalf("golden does not decode: %v", err)
	}
	from := ArtifactVersion{LogicalID: "logical-1", EntryID: "entry-1", RunID: "run-a", Title: "初稿", Revision: 1}
	to := ArtifactVersion{LogicalID: "logical-1", EntryID: "entry-2", RunID: "run-b", Title: "终稿", Revision: 2}
	lines := make([]string, 600)
	for i := range lines {
		lines[i] = "line-" + strconv.Itoa(i) + "\n"
	}
	largeFrom := strings.Join(lines, "")
	largeTo := largeFrom + "tail\n"
	cases := map[string][3]string{
		"small":     {"alpha\nbeta\n", "alpha\nBETA\ngamma\n", ""},
		"large":     {largeFrom, largeTo, ""},
		"identical": {"same\n", "same\n", "same\n"},
	}
	got := []struct {
		Name    string          `json:"name"`
		Compare ArtifactCompare `json:"compare"`
	}{}
	for _, item := range document {
		bodies := cases[item.Name]
		left, right := from, to
		if item.Name == "identical" {
			right = from
		}
		result, err := CompareContent(left, right, bodies[0], bodies[1])
		if err != nil {
			t.Fatalf("%s: %v", item.Name, err)
		}
		got = append(got, struct {
			Name    string          `json:"name"`
			Compare ArtifactCompare `json:"compare"`
		}{Name: item.Name, Compare: result})
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(got); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(buffer.String()) != strings.TrimSpace(string(want)) {
		t.Fatalf("compare differs\n--- got ---\n%s\n--- want ---\n%s", buffer.String(), want)
	}
}

func TestCompareRejectsDifferentLogicalArtifacts(t *testing.T) {
	one := ArtifactVersion{LogicalID: "a", EntryID: "e1", Title: "一", Revision: 1}
	two := ArtifactVersion{LogicalID: "b", EntryID: "e2", Title: "二", Revision: 2}
	if _, err := CompareContent(one, two, "x", "y"); err == nil {
		t.Fatal("cross-artifact comparison accepted")
	}
}
