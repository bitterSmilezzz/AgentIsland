// Package sms holds NOT-03's sending-side judgement: phone-number validation,
// the idempotency key, the budget/duplicate/bad-number precheck, and the
// carrier receipt state machine. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/sms_guard.rs.
//
// Pure functions only: no provider HTTP, no template rendering, no credentials.
// What is not here is deliberate — supplier interaction needs a real provider
// contract and credentials.
package sms

import (
	"strings"
)

// NumberError is why a number was refused. It never carries the number itself.
type NumberError string

const (
	NumberEmpty             NumberError = "empty"
	NumberNotE164           NumberError = "not_e164"
	NumberNonDigit          NumberError = "non_digit"
	NumberTooLong           NumberError = "too_long"
	NumberCountryNotAllowed NumberError = "country_not_allowed"
)

// ValidateNumber checks E.164 shape and the allowed-country list. The country
// code is decided by the list, not guessed from the number: a number like
// 8613800138000 could be country 86 or 861, and only the operator's list says
// which. An empty list allows no country code at all (fail closed).
func ValidateNumber(number string, allowedCountries []string) NumberError {
	trimmed := strings.TrimSpace(number)
	if trimmed == "" {
		return NumberEmpty
	}
	if !strings.HasPrefix(trimmed, "+") {
		return NumberNotE164
	}
	digits := trimmed[1:]
	if digits == "" {
		return NumberNotE164
	}
	for _, c := range digits {
		if c < '0' || c > '9' {
			return NumberNonDigit
		}
	}
	if digits[0] == '0' {
		return NumberNotE164
	}
	if len(digits) > 15 {
		return NumberTooLong
	}
	if countryCode(digits, allowedCountries) == "" {
		return NumberCountryNotAllowed
	}
	return ""
}

// countryCode returns the longest allowed country code that prefixes digits.
func countryCode(digits string, allowed []string) string {
	best := ""
	for _, candidate := range allowed {
		if candidate == "" || len(candidate) > 3 || len(candidate) > len(digits) {
			continue
		}
		if !strings.HasPrefix(digits, candidate) {
			continue
		}
		if len(candidate) > len(best) {
			best = candidate
		}
	}
	return best
}

// CountryOf recovers the country code of an accepted number.
func CountryOf(number string, allowedCountries []string) string {
	digits := strings.TrimPrefix(strings.TrimSpace(number), "+")
	if digits == "" || digits == number {
		return ""
	}
	for _, c := range digits {
		if c < '0' || c > '9' {
			return ""
		}
	}
	return countryCode(digits, allowedCountries)
}

// IdempotencyKey is this repo's stable key for one (event, number) pair. The
// body never enters it: a different body is a new message, not a replay.
func IdempotencyKey(eventID, number string) string {
	return eventID + "|" + number
}

// BudgetVerdict is the budget half of the precheck.
type BudgetVerdict string

const (
	BudgetAllowed      BudgetVerdict = "allowed"
	BudgetExhausted    BudgetVerdict = "exhausted"
	BudgetUnconfigured BudgetVerdict = "unconfigured"
)

// SendRefusal is why a send was refused. Code() is the only text it gives out:
// no number, no body.
type SendRefusal struct {
	Kind   string
	Number NumberError
	Budget BudgetVerdict
}

// Code returns the fixed refusal code.
func (r SendRefusal) Code() string {
	switch r.Kind {
	case "bad_number":
		return string(r.Number)
	case "no_budget":
		return string(r.Budget)
	}
	return r.Kind
}

// Precheck is the send-side gate: duplicate, then budget, then number. All
// three must pass or the send never happens. Order matters for cost: a replay
// must not be evaluated against the budget at all.
func Precheck(number, eventID string, allowedCountries []string, alreadySent func(key string) bool, spent uint64, limit *uint64) *SendRefusal {
	if alreadySent != nil && alreadySent(IdempotencyKey(eventID, number)) {
		return &SendRefusal{Kind: "duplicate"}
	}
	verdict := BudgetAllowed
	if limit == nil {
		verdict = BudgetUnconfigured
	} else if spent >= *limit {
		verdict = BudgetExhausted
	}
	if verdict != BudgetAllowed {
		return &SendRefusal{Kind: "no_budget", Budget: verdict}
	}
	if errCode := ValidateNumber(number, allowedCountries); errCode != "" {
		return &SendRefusal{Kind: "bad_number", Number: errCode}
	}
	return nil
}

// ReceiptState is one SMS's delivery state.
type ReceiptState string

const (
	ReceiptAccepted    ReceiptState = "accepted"
	ReceiptDelivered   ReceiptState = "delivered"
	ReceiptUndelivered ReceiptState = "undelivered"
	ReceiptTimeout     ReceiptState = "timeout"
)

// Terminal reports whether the state can no longer change.
func (s ReceiptState) Terminal() bool {
	return s == ReceiptDelivered || s == ReceiptUndelivered || s == ReceiptTimeout
}

// ReceiptRefusal is why a receipt was refused.
type ReceiptRefusal string

const (
	ReceiptAlreadyTerminal ReceiptRefusal = "already_terminal"
)

// ReceiptTimeoutMS is the default carrier receipt window: 72 hours.
const ReceiptTimeoutMS int64 = 72 * 60 * 60 * 1000

// Fulfillment is one message's delivery record.
type Fulfillment struct {
	MessageID    string
	State        ReceiptState
	AcceptedAtMS int64
	UpdatedAtMS  int64
}

// Accepted starts a record at the moment the provider accepted it.
func Accepted(messageID string, acceptedAtMS int64) Fulfillment {
	return Fulfillment{MessageID: messageID, State: ReceiptAccepted, AcceptedAtMS: acceptedAtMS, UpdatedAtMS: acceptedAtMS}
}

// ApplyReceipt applies an async carrier receipt. A terminal state refuses any
// further receipt: a late delivery cannot rewrite a failure, and a late failure
// cannot rewrite a delivery.
func (f *Fulfillment) ApplyReceipt(delivered bool, nowMS int64) ReceiptRefusal {
	if f.State.Terminal() {
		return ReceiptAlreadyTerminal
	}
	if delivered {
		f.State = ReceiptDelivered
	} else {
		f.State = ReceiptUndelivered
	}
	f.UpdatedAtMS = nowMS
	return ""
}

// CheckTimeout moves an accepted record to Timeout once the window has passed.
func (f *Fulfillment) CheckTimeout(nowMS, timeoutMS int64) bool {
	if f.State == ReceiptAccepted && nowMS-f.AcceptedAtMS >= timeoutMS {
		f.State = ReceiptTimeout
		f.UpdatedAtMS = nowMS
		return true
	}
	return false
}
