package layout

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

type geometryFixture struct {
	Case struct {
		Display  DisplayArea       `json:"display"`
		Windows  []WindowCandidate `json:"windows"`
		Template Template          `json:"template"`
		Gap      float64           `json:"gap"`
	} `json:"case"`
	Result struct {
		Geometry *Geometry `json:"geometry"`
		Error    *string   `json:"error"`
	} `json:"result"`
}

func TestPreviewGeometryMatchesRust(t *testing.T) {
	data, err := os.ReadFile("testdata/geometry.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []geometryFixture
	if err := json.Unmarshal(data, &fixtures); err != nil || len(fixtures) != 21 {
		t.Fatalf("fixture: %v (%d cases)", err, len(fixtures))
	}
	for index, fixture := range fixtures {
		geometry, err := PreviewGeometry(fixture.Case.Display, fixture.Case.Windows, fixture.Case.Template, fixture.Case.Gap)
		if fixture.Result.Error != nil {
			if err == nil || err.Error() != *fixture.Result.Error {
				t.Fatalf("case %d: got %v want error %q", index, err, *fixture.Result.Error)
			}
			continue
		}
		if err != nil {
			t.Fatalf("case %d: %v", index, err)
		}
		if !reflect.DeepEqual(geometry, *fixture.Result.Geometry) {
			t.Fatalf("case %d: got %+v want %+v", index, geometry, *fixture.Result.Geometry)
		}
	}
}
