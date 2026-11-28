package update

import (
	"testing"
)

func TestSemverComparisonIsNumericNotLexical(t *testing.T) {
	ten, ok := ParseSemver("0.0.10")
	if !ok {
		t.Fatal("parse failed")
	}
	nine, ok := ParseSemver("0.0.9")
	if !ok {
		t.Fatal("parse failed")
	}
	if !nine.less(ten) {
		t.Fatal("0.0.9 must sort below 0.0.10")
	}
	version, ok := ParseSemver("v0.0.10")
	if !ok || !version.equal(ten) {
		t.Fatal("leading v must be accepted")
	}
	for _, malformed := range []string{"", "1.2", "1.2.3.4", "a.b.c", "1.2.x"} {
		if _, ok := ParseSemver(malformed); ok {
			t.Fatalf("%q must be rejected", malformed)
		}
	}
}
