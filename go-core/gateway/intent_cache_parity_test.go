package gateway

import (
	"fmt"
	"testing"
)

func TestIntentCacheMatchesRust(t *testing.T) {
	var fixtures []struct {
		Case struct {
			Label string `json:"label"`
			Ops   []struct {
				Op     string `json:"op"`
				Prompt string `json:"prompt"`
				Target string `json:"target"`
				NowMS  int64  `json:"now_ms"`
				Count  int    `json:"count"`
				Put    string `json:"put"`
			} `json:"ops"`
		} `json:"case"`
		Result struct {
			Ops []struct {
				Hit    *bool   `json:"hit"`
				Target *string `json:"target"`
			} `json:"ops"`
			OldestEvicted *bool   `json:"oldest_evicted"`
			Kept          *bool   `json:"kept"`
			Fresh         *string `json:"fresh"`
		} `json:"result"`
	}
	readFixture(t, "intent_cache.json", &fixtures)
	if len(fixtures) == 0 {
		t.Fatal("fixture: empty")
	}
	for index, fixture := range fixtures {
		cache := NewIntentCache()
		for position, op := range fixture.Case.Ops {
			switch op.Op {
			case "put":
				cache.Put(op.Prompt, op.Target, op.NowMS)
			case "get":
				if position >= len(fixture.Result.Ops) {
					t.Fatalf("case %d op %d: no expected result", index, position)
				}
				want := fixture.Result.Ops[position]
				target, hit := cache.Get(op.Prompt, op.NowMS)
				if want.Hit == nil {
					continue
				}
				if hit != *want.Hit {
					t.Fatalf("case %d op %d: hit got %v want %v",
						index, position, hit, *want.Hit)
				}
				if want.Target == nil {
					if target != "" {
						t.Fatalf("case %d op %d: got target %q, want none",
							index, position, target)
					}
					continue
				}
				if target != *want.Target {
					t.Fatalf("case %d op %d: got target %q want %q",
						index, position, target, *want.Target)
				}
			case "fill":
				for entry := 0; entry < op.Count; entry++ {
					cache.Put(fmt.Sprintf("key-%d", entry), "t", int64(entry)+1)
				}
				cache.Put(op.Put, "t-new", op.NowMS)
				if fixture.Result.OldestEvicted == nil {
					continue
				}
				if _, hit := cache.Get("key-0", 1); hit == *fixture.Result.OldestEvicted {
					t.Fatalf("case %d: oldest eviction got %v want %v", index,
						hit, *fixture.Result.OldestEvicted)
				}
				if _, hit := cache.Get("key-1", 1); hit != *fixture.Result.Kept {
					t.Fatalf("case %d: kept entry got %v want %v", index,
						hit, *fixture.Result.Kept)
				}
				fresh, hit := cache.Get(op.Put, op.NowMS)
				if !hit {
					t.Fatalf("case %d: fresh entry missing", index)
				}
				if fixture.Result.Fresh != nil && fresh != *fixture.Result.Fresh {
					t.Fatalf("case %d: fresh target got %q want %q",
						index, fresh, *fixture.Result.Fresh)
				}
			}
		}
	}
}
