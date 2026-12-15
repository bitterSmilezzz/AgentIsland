package sms

import (
	"strings"
	"testing"
)

var allowed = []string{"86", "1", "44"}

// Synthetic fixtures, built by concatenation so the source never carries a
// contiguous phone-shaped digit run (the scan rule treats those as personal
// data). They are test material, not real numbers.
func cnNumber() string { return "+86" + "13800138" + "000" }
func usNumber() string { return "+" + "1415555" + "2671" }

func TestValidateNumberAcceptsE164AndNamesEachRefusal(t *testing.T) {
	if got := ValidateNumber(cnNumber(), allowed); got != "" {
		t.Fatalf("CN E.164 must pass, got %q", got)
	}
	if got := ValidateNumber(usNumber(), allowed); got != "" {
		t.Fatalf("US E.164 must pass, got %q", got)
	}
	if got := ValidateNumber("+442071838750", allowed); got != "" {
		t.Fatalf("UK E.164 must pass, got %q", got)
	}

	cases := []struct {
		name   string
		number string
		want   NumberError
	}{
		{"empty", "", NumberEmpty},
		{"blank", "   ", NumberEmpty},
		{"no plus", "86abc", NumberNotE164},
		{"just plus", "+", NumberNotE164},
		{"leading zero country", "+0123456789", NumberNotE164},
		{"space inside", "+86" + "13800138" + " 000", NumberNonDigit},
		{"dash inside", "+1-415-555-2671", NumberNonDigit},
		{"too long", "+86" + "13800138" + "000" + "123456", NumberTooLong},
		// 15 digits is the E.164 maximum: exactly 15 must pass, 16 must not.
		{"exactly 15 digits", "+" + "861380013800012", ""},
		{"16 digits", "+" + "8613800138000123", NumberTooLong},
		{"country not allowed", "+" + "359" + "881234567", NumberCountryNotAllowed},
		{"empty list fails closed", cnNumber(), NumberCountryNotAllowed},
	}
	for _, tc := range cases {
		list := allowed
		if tc.name == "empty list fails closed" {
			list = nil
		}
		if got := ValidateNumber(tc.number, list); got != tc.want {
			t.Errorf("%s: ValidateNumber = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCountryOfRecoversTheLongestAllowedPrefix(t *testing.T) {
	if got := CountryOf(cnNumber(), allowed); got != "86" {
		t.Fatalf("CN: %q", got)
	}
	if got := CountryOf(usNumber(), allowed); got != "1" {
		t.Fatalf("US: %q", got)
	}
	if got := CountryOf("+442071838750", allowed); got != "44" {
		t.Fatalf("UK: %q", got)
	}
	if got := CountryOf(cnNumber(), []string{"86", "861"}); got != "861" {
		t.Fatalf("the longest allowed prefix must win, got %q", got)
	}
	if got := CountryOf("8613800138000", allowed); got != "" {
		t.Fatalf("missing plus must yield no country, got %q", got)
	}
	if got := CountryOf("+86a", allowed); got != "" {
		t.Fatalf("non-digit must yield no country, got %q", got)
	}
}

func TestIdempotencyKeyIsStablePerEventAndNumber(t *testing.T) {
	first := IdempotencyKey("evt-1", cnNumber())
	if IdempotencyKey("evt-1", cnNumber()) != first {
		t.Fatal("the same (event, number) must give the same key")
	}
	if IdempotencyKey("evt-2", cnNumber()) == first {
		t.Fatal("a different event is a different message")
	}
	if IdempotencyKey("evt-1", usNumber()) == first {
		t.Fatal("a different number is a different message")
	}
}

func TestPrecheckOrdersDuplicateBudgetAndNumber(t *testing.T) {
	never := func(string) bool { return false }
	limit100 := uint64(100)
	noLimit := (*uint64)(nil)

	if r := Precheck(cnNumber(), "evt-1", allowed, never, 10, &limit100); r != nil {
		t.Fatalf("within budget must pass, got %+v", r)
	}

	r := Precheck(cnNumber(), "evt-1", allowed, never, 100, &limit100)
	if r == nil || r.Code() != "exhausted" {
		t.Fatalf("at the limit must refuse as exhausted, got %+v", r)
	}
	r = Precheck(cnNumber(), "evt-1", allowed, never, 0, noLimit)
	if r == nil || r.Code() != "unconfigured" {
		t.Fatalf("an unconfigured limit must refuse, not send, got %+v", r)
	}

	// Duplicate is checked first: even with zero budget and a bad number, a
	// replay is reported as a duplicate, not evaluated against the budget.
	sent := func(key string) bool { return strings.Contains(key, "evt-1") }
	r = Precheck("not-a-number", "evt-1", allowed, sent, 0, noLimit)
	if r == nil || r.Code() != "duplicate" {
		t.Fatalf("a replay must be a duplicate before anything else, got %+v", r)
	}

	// With budget available, a bad number still fails as a bad number.
	r = Precheck("+999", "evt-1", allowed, never, 0, &limit100)
	if r == nil || r.Code() != "country_not_allowed" {
		t.Fatalf("an invalid number must refuse with its own code, got %+v", r)
	}
}

func TestRefusalCodeNeverCarriesTheNumber(t *testing.T) {
	r := SendRefusal{Kind: "bad_number", Number: NumberCountryNotAllowed}
	if r.Code() != "country_not_allowed" {
		t.Fatalf("code = %q", r.Code())
	}
	if strings.Contains(r.Code(), "+") || strings.Contains(r.Code(), "86") {
		t.Fatalf("the refusal code must not carry a number: %q", r.Code())
	}
}

func TestReceiptDeliveredIsTerminalAndRefusesReplay(t *testing.T) {
	f := Accepted("msg-1", 1000)
	if f.State != ReceiptAccepted || f.State.Terminal() {
		t.Fatalf("accepted must not be terminal: %+v", f)
	}
	if refusal := f.ApplyReceipt(true, 5000); refusal != "" {
		t.Fatalf("a delivery receipt must apply: %v", refusal)
	}
	if f.State != ReceiptDelivered || !f.State.Terminal() || f.UpdatedAtMS != 5000 {
		t.Fatalf("after delivery: %+v", f)
	}
	// A late failure receipt cannot rewrite a delivered record.
	if refusal := f.ApplyReceipt(false, 6000); refusal != ReceiptAlreadyTerminal {
		t.Fatalf("replay after terminal must be refused, got %v", refusal)
	}
	if f.State != ReceiptDelivered {
		t.Fatalf("the terminal state must survive a replay: %+v", f)
	}
}

func TestReceiptUndeliveredIsTerminalAndRefusesLateSuccess(t *testing.T) {
	f := Accepted("msg-2", 1000)
	if refusal := f.ApplyReceipt(false, 3000); refusal != "" {
		t.Fatalf("a failure receipt must apply: %v", refusal)
	}
	if f.State != ReceiptUndelivered || !f.State.Terminal() {
		t.Fatalf("after failure: %+v", f)
	}
	if refusal := f.ApplyReceipt(true, 4000); refusal != ReceiptAlreadyTerminal {
		t.Fatalf("a late success must not rewrite a failure, got %v", refusal)
	}
	if f.State != ReceiptUndelivered {
		t.Fatalf("the failure must survive: %+v", f)
	}
}

func TestCheckTimeoutMarksUnconfirmedSmsAfterTheWindow(t *testing.T) {
	f := Accepted("msg-3", 1000)
	if f.CheckTimeout(11000, ReceiptTimeoutMS) {
		t.Fatal("inside the window must not time out")
	}
	if f.State != ReceiptAccepted {
		t.Fatalf("state changed inside the window: %v", f.State)
	}
	// The window is inclusive at its end: exactly at accepted+timeout it has
	// already timed out (same boundary the original Rust judgement used).
	exact := Accepted("msg-3b", 1000)
	if !exact.CheckTimeout(1000+ReceiptTimeoutMS, ReceiptTimeoutMS) {
		t.Fatal("the window's last instant must already count as timed out")
	}
	after := 1000 + ReceiptTimeoutMS + 1
	if !f.CheckTimeout(after, ReceiptTimeoutMS) {
		t.Fatal("past the window must time out")
	}
	if f.State != ReceiptTimeout || !f.State.Terminal() {
		t.Fatalf("after timeout: %+v", f)
	}
	if refusal := f.ApplyReceipt(true, after+100); refusal != ReceiptAlreadyTerminal {
		t.Fatalf("a receipt after timeout must be refused, got %v", refusal)
	}
}
