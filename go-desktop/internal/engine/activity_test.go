package engine

import "testing"

func TestTimeAgoTextMatchesRust(t *testing.T) {
	if value := TimeAgoText(nil); value != "—" {
		t.Fatalf("nil: %s", value)
	}
	for seconds, want := range map[float64]string{2: "刚刚", 30: "30s 前", 90: "1m 前", 7200: "2h 前"} {
		value := seconds
		if got := TimeAgoText(&value); got != want {
			t.Fatalf("%.0f: %s != %s", seconds, got, want)
		}
	}
}
