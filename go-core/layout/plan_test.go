package layout

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

type planFixture struct {
	Case struct {
		Placements []Placement       `json:"placements"`
		Candidates []WindowCandidate `json:"candidates"`
		Domains    []*Domain         `json:"domains"`
		Displays   []DisplayArea     `json:"displays"`
		Obstacles  []Obstacle        `json:"obstacles"`
	} `json:"case"`
	Result struct {
		Steps []Step  `json:"steps"`
		Error *string `json:"error"`
	} `json:"result"`
}

func TestBuildPlanMatchesRust(t *testing.T) {
	data, err := os.ReadFile("testdata/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []planFixture
	if err := json.Unmarshal(data, &fixtures); err != nil || len(fixtures) != 12 {
		t.Fatalf("fixture: %v (%d cases)", err, len(fixtures))
	}
	for index, fixture := range fixtures {
		steps, err := Build(fixture.Case.Placements, fixture.Case.Candidates, fixture.Case.Domains, fixture.Case.Displays, fixture.Case.Obstacles)
		if fixture.Result.Error != nil {
			if err == nil || err.Error() != *fixture.Result.Error {
				t.Fatalf("case %d: got %v want %q", index, err, *fixture.Result.Error)
			}
			continue
		}
		if err != nil {
			t.Fatalf("case %d: %v", index, err)
		}
		if !reflect.DeepEqual(steps, fixture.Result.Steps) {
			t.Fatalf("case %d: got %+v want %+v", index, steps, fixture.Result.Steps)
		}
	}
}
