package gateway

import "testing"

// The direct multiply-then-divide wrapped int64 long before the answer did:
// 1e13 tokens at 1e9 micro-units per million costs 1e16 micro-units, but
// tokens*pricePerM is 1e22 and wrapped to 1.86e12 — thousands of times too
// small. Money that overflows is money silently lost from the bill.
func TestPerMillionDoesNotOverflow(t *testing.T) {
	for _, c := range []struct {
		name          string
		tokens, price int64
		want          int64
	}{
		{"large product", 1e13, 1e9, 1e16},
		{"large price small tokens", 999999, 9e18, 9e18 * 999999 / 1_000_000},
		{"normal small", 1000, 150, 0},
		{"exact million", 1_000_000, 150, 150},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := perMillion(c.tokens, c.price); got != c.want {
				t.Fatalf("perMillion(%d,%d)=%d want %d", c.tokens, c.price, got, c.want)
			}
		})
	}
}
