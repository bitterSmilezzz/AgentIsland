package gateway

import (
	"errors"
	"sort"
)

// Price is one tier's unit prices, in micro-units of currency per million
// tokens. Integers are used on purpose: money that goes through a float
// eventually disagrees with itself, and a ledger has to reconcile.
// The YAML tags are part of the contract: configuration decoding is strict, so
// a field without a tag is a refusal rather than a silently ignored price.
type Price struct {
	// Model names the route this tier prices. "*" is the fallback tier.
	Model string `yaml:"model" json:"model"`
	// InputPerM is the price of one million uncached input tokens.
	InputPerM int64 `yaml:"input_per_m" json:"input_per_m"`
	// CachedInputPerM is the price of one million cache-read input tokens.
	CachedInputPerM int64 `yaml:"cached_input_per_m" json:"cached_input_per_m"`
	// CacheWritePerM is the price of one million cache-write input tokens.
	CacheWritePerM int64 `yaml:"cache_write_per_m" json:"cache_write_per_m"`
	// OutputPerM is the price of one million output tokens.
	OutputPerM int64 `yaml:"output_per_m" json:"output_per_m"`
	// ReasoningPerM prices reasoning tokens separately when a provider bills
	// them apart from output. Zero means "included in output".
	ReasoningPerM int64 `yaml:"reasoning_per_m" json:"reasoning_per_m"`
}

// The pricing refusal codes.
const (
	PriceNegative        = "price_negative"
	PriceDuplicateTier   = "price_duplicate_tier"
	PriceMissingFallback = "price_missing_fallback"
)

// PriceRefusal is the reason a price table was rejected.
type PriceRefusal struct {
	Code  string
	Model string
}

func (e *PriceRefusal) Error() string {
	if e.Model == "" {
		return e.Code
	}
	return e.Code + ": " + e.Model
}

// PriceTable resolves a model to its tier. Tiers are matched by exact model
// name first, then by the "*" tier; a table with neither for a model reports
// "unpriced" instead of inventing a number.
type PriceTable struct {
	tiers    map[string]Price
	fallback *Price
}

// NewPriceTable validates a price table. Negative prices and duplicate tiers
// are refused: either would make a bill that cannot be explained.
func NewPriceTable(prices []Price) (*PriceTable, error) {
	table := &PriceTable{tiers: make(map[string]Price, len(prices))}
	for _, price := range prices {
		if price.InputPerM < 0 || price.CachedInputPerM < 0 || price.CacheWritePerM < 0 ||
			price.OutputPerM < 0 || price.ReasoningPerM < 0 {
			return nil, &PriceRefusal{Code: PriceNegative, Model: price.Model}
		}
		if price.Model == "*" {
			if table.fallback != nil {
				return nil, &PriceRefusal{Code: PriceDuplicateTier, Model: price.Model}
			}
			copied := price
			table.fallback = &copied
			continue
		}
		if _, exists := table.tiers[price.Model]; exists {
			return nil, &PriceRefusal{Code: PriceDuplicateTier, Model: price.Model}
		}
		table.tiers[price.Model] = price
	}
	return table, nil
}

// Tier returns the price for a model and whether one was found. A miss is not
// an error: a model with no price is simply not billed, and the caller reports
// it as unpriced rather than as free.
func (t *PriceTable) Tier(model string) (Price, bool) {
	if tier, ok := t.tiers[model]; ok {
		return tier, true
	}
	if t.fallback != nil {
		return *t.fallback, true
	}
	return Price{}, false
}

// Cost is what one request costs, in micro-units. Priced reports whether a tier
// covered the model: an unpriced model has no cost, which is not the same as a
// cost of zero.
type Cost struct {
	Micro      int64
	Priced     bool
	Model      string
	Input      int64
	Output     int64
	Cached     int64
	CacheWrite int64
	Reasoning  int64
}

// priceCharges is one usage report against one tier.
//
// Input tokens are counted as a total, so the cached and cache-write parts are
// subtracted out and priced at their own rate instead of being charged at the
// full input rate a second time. Reasoning tokens are billed at their own rate
// only when the tier declares one; otherwise they are already inside output and
// charging them again would double bill.
func (t *PriceTable) priceCharges(model string, usage map[string]int64) Cost {
	tier, ok := t.Tier(model)
	if !ok {
		return Cost{Model: model, Priced: false}
	}
	cost := Cost{Model: model, Priced: true}
	input := positive(usage["input"])
	cached := positive(usage["cached_input"])
	cacheWrite := positive(usage["cache_write_input"])
	output := positive(usage["output"])
	reasoning := positive(usage["reasoning"])

	// The cached parts are subsets of the input total; subtracting them keeps
	// the sum from charging one token at two rates.
	plainInput := input - cached - cacheWrite
	if plainInput < 0 {
		plainInput = 0
	}
	cost.Input = plainInput
	cost.Cached = cached
	cost.CacheWrite = cacheWrite
	cost.Output = output
	cost.Reasoning = reasoning

	total := perMillion(plainInput, tier.InputPerM) +
		perMillion(cached, tier.CachedInputPerM) +
		perMillion(cacheWrite, tier.CacheWritePerM) +
		perMillion(output, tier.OutputPerM)
	if tier.ReasoningPerM > 0 {
		total += perMillion(reasoning, tier.ReasoningPerM)
	}
	cost.Micro = total
	return cost
}

// perMillion converts a token count and a per-million price into micro-units,
// rounding down: a bill may understate by less than one micro-unit, never
// overstate.
func perMillion(tokens, pricePerM int64) int64 {
	if tokens <= 0 || pricePerM <= 0 {
		return 0
	}
	return tokens * pricePerM / 1_000_000
}

func positive(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}

// TokenBill is one token's total across a set of ledger entries.
type TokenBill struct {
	Token string
	Group string
	// Requests counts entries that were actually served.
	Requests int
	// Unpriced counts entries whose model no tier covered. They are listed
	// separately so a total never looks complete when it is not.
	Unpriced int
	// Micro sums the priced entries only.
	Micro int64
	// Usage sums the recorded accounting; a nil map means "nothing recorded".
	Usage map[string]int64
}

// BillByToken groups ledger entries per token and prices them.
//
// Entries with no recorded usage are counted as unpriced usage rather than as
// zero: an incomplete record must not silently lower a bill. The same applies
// to a model with no tier.
func BillByToken(table *PriceTable, entries []BillEntry) []TokenBill {
	bills := map[string]*TokenBill{}
	order := make([]string, 0, len(bills))
	for _, entry := range entries {
		bill, ok := bills[entry.Token]
		if !ok {
			bill = &TokenBill{Token: entry.Token, Group: entry.Group}
			bills[entry.Token] = bill
			order = append(order, entry.Token)
		}
		bill.Requests++
		cost := table.priceCharges(entry.Model, entry.Usage)
		if !cost.Priced || entry.Usage == nil {
			bill.Unpriced++
			continue
		}
		bill.Micro += cost.Micro
		if bill.Usage == nil {
			bill.Usage = map[string]int64{}
		}
		for key, value := range entry.Usage {
			bill.Usage[key] += value
		}
	}
	sort.Strings(order)
	out := make([]TokenBill, 0, len(order))
	for _, token := range order {
		out = append(out, *bills[token])
	}
	return out
}

// BillByTokenWithHistory prices each entry using the table in force at its
// own timestamp. A nil history keeps the original behaviour: every entry is
// priced at the single current table.
//
// A time before the first declared version has no known price. Such an entry
// is counted as unpriced rather than being silently repriced: an invoice that
// changes when an operator edits a price table is not an invoice.
func BillByTokenWithHistory(current *PriceTable, history *PriceHistory, entries []BillEntry) []TokenBill {
	// A history with no versions means the same thing as no history at all.
	// Treating the two differently would make an empty price_history list
	// silently unprice every request, which is a trap in a config file.
	if history == nil || history.Empty() {
		return BillByToken(current, entries)
	}
	priced := make([]BillEntry, 0, len(entries))
	unpriced := make([]BillEntry, 0)
	for _, entry := range entries {
		if _, ok := history.At(entry.AtMS); !ok {
			unpriced = append(unpriced, entry)
			continue
		}
		priced = append(priced, entry)
		// BillByToken takes one table, so price each historical group separately
		// and merge below. The alternative — a table-per-entry argument — would
		// change the public function for every existing caller.
	}
	if len(priced) == 0 && len(unpriced) == 0 {
		return []TokenBill{}
	}
	// Group entries by their resolved table, then merge the per-table bills.
	groups := map[*PriceTable][]BillEntry{}
	order := []*PriceTable{}
	for _, entry := range priced {
		table, _ := history.At(entry.AtMS)
		if _, seen := groups[table]; !seen {
			order = append(order, table)
		}
		groups[table] = append(groups[table], entry)
	}
	byToken := map[string]*TokenBill{}
	tokenOrder := []string{}
	merge := func(bills []TokenBill) {
		for _, bill := range bills {
			acc, ok := byToken[bill.Token]
			if !ok {
				acc = &TokenBill{Token: bill.Token, Group: bill.Group}
				byToken[bill.Token] = acc
				tokenOrder = append(tokenOrder, bill.Token)
			}
			acc.Requests += bill.Requests
			acc.Unpriced += bill.Unpriced
			acc.Micro += bill.Micro
			if acc.Usage == nil && bill.Usage != nil {
				acc.Usage = map[string]int64{}
			}
			for key, value := range bill.Usage {
				acc.Usage[key] += value
			}
		}
	}
	for _, table := range order {
		merge(BillByToken(table, groups[table]))
	}
	// Entries with no effective table are billed by a table with no tiers,
	// which reports them as unpriced without inventing a number.
	if len(unpriced) > 0 {
		none, _ := NewPriceTable(nil)
		merge(BillByToken(none, unpriced))
	}
	sort.Strings(tokenOrder)
	out := make([]TokenBill, 0, len(tokenOrder))
	for _, token := range tokenOrder {
		out = append(out, *byToken[token])
	}
	return out
}

// BillEntry is the part of a ledger entry billing needs. It is a separate shape
// so the ledger package does not have to know about prices.
type BillEntry struct {
	Token string
	// Project is the project frozen in the ledger at request time.
	Project string
	Model   string
	Group   string
	Usage   map[string]int64
	// AtMS is the request's own timestamp. It is zero for callers without a
	// journal; zero means "no time known" and therefore no historical version
	// can be selected — the caller must pass the current table explicitly.
	AtMS int64
}

// ErrUnpriced reports a model the price table does not cover.
var ErrUnpriced = errors.New("gateway: model has no price")
