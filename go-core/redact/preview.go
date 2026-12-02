package redact

import "sort"

// Preview describes how the configured policies process a local text sample.
type Preview struct {
	// Text includes unmatched content and content left clear by the policy.
	Text string `json:"text"`
	// Lines renders Text with the rewritten spans marked, for reading.
	Lines []PreviewLine `json:"lines"`
	// Categories reports the effective policy for every supported category.
	Categories []PreviewCategory `json:"categories"`
	// InClear are the categories the policy leaves untouched. They are listed
	// by name because their values are NOT rewritten: anything in this list
	// leaves the machine in clear.
	InClear []Kind `json:"in_clear"`
	// Total is how many spans were rewritten.
	Total int `json:"total"`
}

// PreviewLine is one rewritten span and what replaced it.
type PreviewLine struct {
	Kind   Kind   `json:"kind"`
	Policy Policy `json:"policy"`
	// Replacement is what the upstream sees in this span. For a mask it is the
	// masked form; for a pseudonym it is the placeholder. It is never the
	// original value.
	Replacement string `json:"replacement"`
	// Count is how many spans of this kind were rewritten together.
	Count int `json:"count"`
	// Start and End are where Replacement sits in Text, counted in runes.
	//
	// They exist so a reader can see which occurrence of a value was rewritten
	// instead of guessing: one identifier written twice produces two lines with
	// the same kind and the same replacement, and only these offsets tell them
	// apart. Runes, not bytes — a byte offset would land mid-character as soon
	// as the sample carries one Chinese character, and a highlighter that
	// trusts it would mark the wrong bytes.
	Start int `json:"start"`
	End   int `json:"end"`
}

// PreviewCategory is one declared category and what the policy does with it.
type PreviewCategory struct {
	Kind   Kind   `json:"kind"`
	Policy Policy `json:"policy"`
	// Matched is how many spans of this kind the detector produced.
	//
	// For an off category it is always 0 because the detector skips an off
	// category outright — it never looks. So 0 here means "not measured" for
	// LeavesInClear categories and "measured, none found" for the rest. The
	// flag is what tells the two apart; a reader must not take 0 alone as
	// "none present".
	Matched int `json:"matched"`
	// LeavesInClear is true when the policy is off: matching spans of this
	// kind go upstream verbatim, and the detector does not even scan for them.
	LeavesInClear bool `json:"leaves_in_clear"`
}

// PreviewSample applies the configured redaction switch and policies to text.
// A fresh redactor gives the sample its own placeholder numbering.
func PreviewSample(text string, policies map[Kind]Policy, enabled bool) Preview {
	if !enabled {
		return Preview{Text: text, InClear: sortedKinds(DefaultPolicies())}
	}
	return New(Config{Policies: policies}).PreviewText(text)
}

// PreviewText reports rewritten text and counts without exposing the restoration map.
func (r *Redactor) PreviewText(text string) Preview {
	res := r.Redact(text)
	preview := Preview{Text: res.Text, Total: len(res.Spans)}
	for _, span := range res.Spans {
		replacement := span.Placeholder
		if replacement == "" {
			// A masked span carries no placeholder; what went out is the mask,
			// which is already in preview.Text. The line names the policy and
			// the count so the reader knows a value was there.
			replacement = maskValue(span.Value, r.cfg.MaskKeep)
		}
		preview.Lines = append(preview.Lines, PreviewLine{
			Kind: span.Kind, Policy: r.policy(span.Kind), Replacement: replacement, Count: 1,
			Start: span.Start, End: span.End,
		})
	}
	for _, kind := range sortedKinds(DefaultPolicies()) {
		policy := r.policy(kind)
		category := PreviewCategory{Kind: kind, Policy: policy, Matched: res.Counts[kind], LeavesInClear: policy == PolicyOff}
		preview.Categories = append(preview.Categories, category)
		if policy == PolicyOff {
			preview.InClear = append(preview.InClear, kind)
		}
	}
	return preview
}

// sortedKinds keeps the category list stable so two previews of the same
// sample are byte-identical regardless of map iteration order.
func sortedKinds(policies map[Kind]Policy) []Kind {
	kinds := make([]Kind, 0, len(policies))
	for kind := range policies {
		kinds = append(kinds, kind)
	}
	sort.Slice(kinds, func(i, j int) bool { return kinds[i] < kinds[j] })
	return kinds
}
