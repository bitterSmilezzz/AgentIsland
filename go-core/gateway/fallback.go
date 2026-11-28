package gateway

// FallbackRefusal is the reason a fallback chain was rejected. The codes are
// stable.
type FallbackRefusal string

// The refusal codes.
const (
	FallbackDuplicateCandidate FallbackRefusal = "duplicate_candidate"
	FallbackChainTooLong       FallbackRefusal = "chain_too_long"
	FallbackEmptyChain         FallbackRefusal = "empty_chain"
)

// Error lets a refusal be returned as an error.
func (r FallbackRefusal) Error() string {
	return string(r)
}

// MaxFallbackChain is the maximum number of candidates in a fallback chain.
const MaxFallbackChain = 8

// ValidateChain checks a fallback chain.
//
// An empty chain, an over long chain and a chain with a repeated candidate
// are all refused: a repeated candidate would walk in circles, and an over
// long chain turns one request into dozens of attempts.
func ValidateChain(chain []string) error {
	if len(chain) == 0 {
		return FallbackEmptyChain
	}
	if len(chain) > MaxFallbackChain {
		return FallbackChainTooLong
	}
	for index, candidate := range chain {
		for _, earlier := range chain[:index] {
			if earlier == candidate {
				return FallbackDuplicateCandidate
			}
		}
	}
	return nil
}

// ShouldFallback reports whether the failure is worth falling back to the
// next candidate.
//
// Only transient failures are: an account or permission failure stays
// invalid on another machine, and throttling states when to come back.
func ShouldFallback(eligibility Eligibility) bool {
	return eligibility == EligibilityTransient
}

// NextCandidate advances the chain. A missing result means the chain is
// exhausted, which is not an error: the caller reports that every candidate
// was tried.
func NextCandidate(chain []string, current string) (string, bool) {
	for index, candidate := range chain {
		if candidate == current {
			if index+1 < len(chain) {
				return chain[index+1], true
			}
			return "", false
		}
	}
	return "", false
}

// FirstCandidate returns the start of the chain.
func FirstCandidate(chain []string) (string, bool) {
	if len(chain) == 0 {
		return "", false
	}
	return chain[0], true
}
