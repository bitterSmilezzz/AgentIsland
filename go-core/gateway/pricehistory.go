package gateway

import (
	"sort"
	"strconv"
)

// PriceVersion is one effective price table. Prices are not rewritten in
// place: a bill that changes when an operator edits config.yaml would make
// every historical invoice unreliable. A version states the instant from
// which its prices apply, so an entry can be priced with the table that was
// in force when the request actually ran.
type PriceVersion struct {
	EffectiveAtMS int64   `yaml:"effective_at_ms" json:"effective_at_ms"`
	Prices        []Price `yaml:"prices" json:"prices"`
}

// PriceHistory is a set of effective tables. At picks the newest version
// whose effective time does not exceed atMS. A time before the first version
// has no known price and is reported as such rather than being priced at a
// table that did not exist yet.
type PriceHistory struct {
	versions []PriceVersion
	tables   []*PriceTable
}

// Price history refusal codes.
const (
	PriceHistoryEmpty     = "price_history_empty"
	PriceHistoryDuplicate = "price_history_duplicate"
)

// PriceHistoryRefusal names the version that made a history unusable.
type PriceHistoryRefusal struct {
	Code string
	AtMS int64
}

func (e *PriceHistoryRefusal) Error() string {
	return e.Code + ": effective_at_ms=" + strconv.FormatInt(e.AtMS, 10)
}

// NewPriceHistory validates the versions and prebuilds one price table per
// version. Validation refuses a duplicate effective time, an invalid table,
// and an empty version: each would make a bill's price ambiguous.
func NewPriceHistory(versions []PriceVersion) (*PriceHistory, error) {
	ordered := append([]PriceVersion(nil), versions...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].EffectiveAtMS < ordered[j].EffectiveAtMS })
	h := &PriceHistory{versions: ordered, tables: make([]*PriceTable, 0, len(ordered))}
	for i, version := range ordered {
		if len(version.Prices) == 0 {
			return nil, &PriceHistoryRefusal{Code: PriceHistoryEmpty, AtMS: version.EffectiveAtMS}
		}
		if i > 0 && ordered[i-1].EffectiveAtMS == version.EffectiveAtMS {
			return nil, &PriceHistoryRefusal{Code: PriceHistoryDuplicate, AtMS: version.EffectiveAtMS}
		}
		table, err := NewPriceTable(version.Prices)
		if err != nil {
			return nil, &PriceHistoryRefusal{Code: err.Error(), AtMS: version.EffectiveAtMS}
		}
		h.tables = append(h.tables, table)
	}
	return h, nil
}

// Empty reports a history that declares no versions. It is distinct from
// "unknown time": an empty declaration means the operator stated no history,
// so the single current table stays authoritative.
func (h *PriceHistory) Empty() bool { return h == nil || len(h.versions) == 0 }

// At returns the price table in force at atMS. The bool is false when the
// request predates every declared version: that is an absence of a known
// price, not a free request.
func (h *PriceHistory) At(atMS int64) (*PriceTable, bool) {
	if h == nil || len(h.versions) == 0 {
		return nil, false
	}
	index := -1
	for i, version := range h.versions {
		if version.EffectiveAtMS <= atMS {
			index = i
			continue
		}
		break
	}
	if index < 0 {
		return nil, false
	}
	return h.tables[index], true
}
