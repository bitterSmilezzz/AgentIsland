package gateway

// Eligibility is the retry eligibility of a failure. It is not the error
// type: the same HTTP status can carry different eligibility depending on
// what it means, and the table only asks whether retrying can change the
// outcome.
type Eligibility string

// The five eligibility classes.
const (
	EligibilityTransient     Eligibility = "transient"
	EligibilityThrottled     Eligibility = "throttled"
	EligibilityCredential    Eligibility = "credential"
	EligibilityRequest       Eligibility = "request"
	EligibilityConfiguration Eligibility = "configuration"
)

// MaxRetriesPerCandidate is the number of retries allowed beyond the first
// attempt against the same candidate.
const MaxRetriesPerCandidate uint32 = 2

// AutoRetryable reports whether an automatic retry before the first byte can
// help. Throttling is excluded: the peer states when to come back.
func (e Eligibility) AutoRetryable() bool {
	return e == EligibilityTransient
}

// Classify maps a transport failure to its retry eligibility.
//
// Account, model and request failures are told apart on purpose: retrying
// cannot buy permissions, and a malformed request fails the same way when
// resent unchanged.
func Classify(failure Failure) Eligibility {
	switch failure.Kind {
	case FailureTimeout, FailureUnavailable, FailureTls, FailureRedirect:
		return EligibilityTransient
	case FailureRateLimited:
		return EligibilityThrottled
	case FailureAuthFailed, FailureRefreshFailed, FailureForbidden:
		return EligibilityCredential
	case FailureInvalidJson, FailureUnsupportedEncoding, FailureTooLarge:
		return EligibilityRequest
	case FailureInvalidAddress, FailureInsecureTransport, FailureInvalidCredential,
		FailureCredentialUnavailable:
		return EligibilityConfiguration
	case FailureHttpStatus:
		switch {
		case failure.Status >= 500 && failure.Status <= 599:
			return EligibilityTransient
		case failure.Status == 429:
			return EligibilityThrottled
		case failure.Status == 401 || failure.Status == 403:
			return EligibilityCredential
		case failure.Status == 400 || failure.Status == 404 || failure.Status == 405 ||
			failure.Status == 413 || failure.Status == 414 || failure.Status == 415 ||
			failure.Status == 422:
			return EligibilityRequest
		}
		// Statuses that are not named above fall to the request side: a
		// request does not buy a different result.
		return EligibilityRequest
	}
	return EligibilityRequest
}

// Budget reports whether another attempt is allowed. Retries are bounded:
//
//	failure stays visible instead of looping forever.
func Budget(eligibility Eligibility, priorRetries uint32) bool {
	return eligibility.AutoRetryable() && priorRetries < MaxRetriesPerCandidate
}
