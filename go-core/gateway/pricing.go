package gateway

import (
	"errors"
	"math"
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
	// PerImage prices one generated picture, in micro-units. Image endpoints
	// are billed per picture by most providers, and a token-only table priced
	// every image request at nothing while looking complete.
	PerImage int64 `yaml:"per_image" json:"per_image"`
	// CharPerM prices one million characters of synthesized speech. Speech is
	// quoted per character rather than per token, and a token-only table priced
	// every speech request at nothing.
	CharPerM int64 `yaml:"char_per_m" json:"char_per_m"`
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
			price.OutputPerM < 0 || price.ReasoningPerM < 0 || price.PerImage < 0 || price.CharPerM < 0 {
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

// The billable parts of one usage report, after the cached and cache-write
// subsets have been subtracted out of the input total. They are kept as counts
// so a group of requests can be priced once instead of per request:
//
// Rounding per request loses real money. At 150 micro-units per million tokens,
// a thousand requests of a thousand tokens each came to zero because every
// request's share was under one micro-unit and floored away, while the same
// million tokens in one request cost 150. Accumulating first and converting
// once keeps the rounding error bounded by a single micro-unit per bill
// instead of growing with the number of requests.
type Charges struct {
	Input      int64
	Cached     int64
	CacheWrite int64
	Output     int64
	Reasoning  int64
	// Images counts produced pictures. It is kept beside the token counts
	// because a bill is one number in one currency: splitting images into a
	// second bill would make a total that cannot be paid.
	Images int64
	// Chars counts the characters of text synthesized into speech, for the same
	// reason: one request can be billed by two different units.
	Chars int64
}

// chargesOf splits one usage report into billable counts. A negative value is
// clamped to zero: a count below zero is not a reading to bill.
func chargesOf(usage map[string]int64) Charges {
	input := positive(usage["input"])
	cached := positive(usage["cached_input"])
	cacheWrite := positive(usage["cache_write_input"])
	// cached + cacheWrite can exceed input when an upstream reports the parts
	// without a consistent total. Subtracting them in turn would wrap into a
	// huge positive "plain" count and bill tokens nobody used.
	parts := saturatingAdd(cached, cacheWrite)
	plain := input
	if parts >= plain {
		plain = 0
	} else {
		plain -= parts
	}
	return Charges{Input: plain, Cached: cached, CacheWrite: cacheWrite,
		Output: positive(usage["output"]), Reasoning: positive(usage["reasoning"]),
		Images: positive(usage["images"]), Chars: positive(usage["characters"])}
}

// Add accumulates another report. Counts add; nothing is rounded here.
func (c *Charges) Add(other Charges) {
	c.Input = saturatingAdd(c.Input, other.Input)
	c.Cached = saturatingAdd(c.Cached, other.Cached)
	c.CacheWrite = saturatingAdd(c.CacheWrite, other.CacheWrite)
	c.Output = saturatingAdd(c.Output, other.Output)
	c.Reasoning = saturatingAdd(c.Reasoning, other.Reasoning)
	c.Images = saturatingAdd(c.Images, other.Images)
	c.Chars = saturatingAdd(c.Chars, other.Chars)
}

// saturatingMul multiplies two non-negative counts, saturating at MaxInt64
// instead of wrapping. A product that wraps turns a large charge into a small
// or negative one, and perMillion reads negatives as zero.
func saturatingMul(a, b int64) int64 {
	if a <= 0 || b <= 0 {
		return 0
	}
	if a > math.MaxInt64/b {
		return math.MaxInt64
	}
	return a * b
}

// saturatingAdd keeps an accumulated token count from wrapping negative.
// chargesOf clamps each reading to non-negative, so a wrap could only come
// from summing more tokens than int64 can hold — which must saturate, never
// turn the whole bill into a negative number that perMillion silently reads
// as zero.
func saturatingAdd(current, delta int64) int64 {
	if delta > 0 && current > math.MaxInt64-delta {
		return math.MaxInt64
	}
	if delta < 0 && current < math.MinInt64-delta {
		return math.MinInt64
	}
	return current + delta
}

// perMillion converts a token count and a per-million price into micro-units,
// rounding down: a bill may understate by less than one micro-unit, never
// overstate. It is applied once per rate per bill, not once per request.
//
// The multiply-then-divide form overflows int64 long before the answer does:
// 1e13 tokens at 1e9 micro-units per million should cost 1e16 micro-units,
// but tokens*pricePerM is 1e22 and wraps to a value thousands of times too
// small. Splitting into quotient and remainder keeps the intermediate in range:
// every product below is at most 1e6 * pricePerM plus tokens*1, both of which
// fit when the final answer fits.
func perMillion(tokens, pricePerM int64) int64 {
	if tokens <= 0 || pricePerM <= 0 {
		return 0
	}
	tq, tr := tokens/1_000_000, tokens%1_000_000
	pq, pr := pricePerM/1_000_000, pricePerM%1_000_000
	// tokens*pricePerM/1e6 expands to tq*pq*1e6 + tq*pr + tr*pq +
	// tr*pr/1e6. Grouped as below, every intermediate fits when the answer
	// does: tq*pricePerM is at most the final answer, tr*pq < pricePerM, and
	// tr*pr < 1e12. The sum itself can still exceed MaxInt64 when the true
	// amount does, and saturates there rather than wrapping negative.
	// tq*pricePerM can itself exceed MaxInt64 when the true amount does, so the
	// multiply is guarded before it wraps: saturating afterwards is too late.
	return saturatingAdd(saturatingMul(tq, pricePerM), saturatingAdd(tr*pq, tr*pr/1_000_000))
}

// priceCharges prices one usage report. It is chargesOf followed by
// priceAccumulated, kept as the unit-level entry point for callers that price
// a single report; bills go through the accumulated form so rounding happens
// once per rate rather than once per request.
func (t *PriceTable) priceCharges(model string, usage map[string]int64) Cost {
	return t.priceAccumulated(model, chargesOf(usage))
}

// priceAccumulated converts accumulated counts into micro-units with one
// rounding step per rate. Reasoning is charged at its own rate only when the
// tier declares one; otherwise it is already inside output.
func (t *PriceTable) priceAccumulated(model string, c Charges) Cost {
	tier, ok := t.Tier(model)
	if !ok {
		return Cost{Model: model, Priced: false, Input: c.Input, Output: c.Output,
			Cached: c.Cached, CacheWrite: c.CacheWrite, Reasoning: c.Reasoning}
	}
	// Sum saturating at every step: a wrapped total is worse than a saturated
	// one, because perMillion reads negatives as zero and the bill would
	// silently lose the whole amount.
	total := saturatingAdd(0, perMillion(c.Input, tier.InputPerM))
	total = saturatingAdd(total, perMillion(c.Cached, tier.CachedInputPerM))
	total = saturatingAdd(total, perMillion(c.CacheWrite, tier.CacheWritePerM))
	total = saturatingAdd(total, perMillion(c.Output, tier.OutputPerM))
	if tier.ReasoningPerM > 0 {
		total = saturatingAdd(total, perMillion(c.Reasoning, tier.ReasoningPerM))
	}
	// A picture is already the unit, so this multiplies without the per-million
	// division. The multiply saturates before it can wrap: a wrapped charge
	// turns into a negative one that perMillion reads as zero.
	total = saturatingAdd(total, saturatingMul(c.Images, tier.PerImage))
	// Characters use the same per-million form as tokens, so the audited
	// quotient/remainder split applies unchanged.
	total = saturatingAdd(total, perMillion(c.Chars, tier.CharPerM))
	return Cost{Micro: total, Priced: true, Model: model, Input: c.Input, Output: c.Output,
		Cached: c.Cached, CacheWrite: c.CacheWrite, Reasoning: c.Reasoning}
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
// BillByToken groups ledger entries per token and prices each group once.
//
// Entries with no recorded usage are counted as unpriced usage rather than as
// zero: an incomplete record must not silently lower a bill. The same applies
// to a model with no tier.
//
// Pricing happens after the counts are summed, not per entry. Rounding each
// request separately loses real money: at 150 micro-units per million tokens,
// a thousand requests of a thousand tokens came to zero because every share
// was under one micro-unit, while the same million tokens in one request cost
// 150. The error is now bounded by one micro-unit per rate per bill.
func BillByToken(table *PriceTable, entries []BillEntry) []TokenBill {
	bills := map[string]*TokenBill{}
	counts := map[string]Charges{}
	order := make([]string, 0, len(entries))
	for _, entry := range entries {
		bill, ok := bills[entry.Token]
		if !ok {
			bill = &TokenBill{Token: entry.Token, Group: entry.Group}
			bills[entry.Token] = bill
			order = append(order, entry.Token)
		}
		bill.Requests++
		if _, ok := table.Tier(entry.Model); !ok || entry.Usage == nil {
			bill.Unpriced++
			continue
		}
		accumulated := counts[entry.Token]
		accumulated.Add(chargesOf(entry.Usage))
		counts[entry.Token] = accumulated
		if bill.Usage == nil {
			bill.Usage = map[string]int64{}
		}
		for key, value := range entry.Usage {
			bill.Usage[key] += value
		}
	}
	// priceAccumulated needs the tier, so it is called per token after the loop;
	// a token whose entries cover several models is priced model by model.
	modelCounts := map[string]map[string]Charges{}
	for _, entry := range entries {
		if _, ok := table.Tier(entry.Model); !ok || entry.Usage == nil {
			continue
		}
		byModel, ok := modelCounts[entry.Token]
		if !ok {
			byModel = map[string]Charges{}
			modelCounts[entry.Token] = byModel
		}
		accumulated := byModel[entry.Model]
		accumulated.Add(chargesOf(entry.Usage))
		byModel[entry.Model] = accumulated
	}
	for token, byModel := range modelCounts {
		models := make([]string, 0, len(byModel))
		for model := range byModel {
			models = append(models, model)
		}
		sort.Strings(models)
		for _, model := range models {
			bills[token].Micro = saturatingAdd(bills[token].Micro, table.priceAccumulated(model, byModel[model]).Micro)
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
			acc.Micro = saturatingAdd(acc.Micro, bill.Micro)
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
