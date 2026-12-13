package server

import (
	"net/http"
	"testing"
)

// The retry whitelists decide which failures may be sent to another member. Both
// were only exercised end to end, and that was not enough: adding http_400 to
// retryableClass kept the whole package green, because no path in the suite
// produced that class. The two functions are the contract, so they are asserted as
// themselves -- the literal membership is the claim, and a new entry has to be a
// deliberate edit that also edits this list.
func TestRetryableStatusNamesOnlyTheStatusesAnotherMemberMightChange(t *testing.T) {
	retryable := []int{
		http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable,
		http.StatusGatewayTimeout, http.StatusInternalServerError,
	}
	for _, status := range retryable {
		if !retryableStatus(status) {
			t.Fatalf("status %d must be retryable: another member can answer differently", status)
		}
	}
	// Request-shaped failures are the same answer everywhere; resending them only
	// multiplies the bill.
	refused := []int{
		http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden,
		http.StatusNotFound, http.StatusUnprocessableEntity, http.StatusOK,
	}
	for _, status := range refused {
		if retryableStatus(status) {
			t.Fatalf("status %d must not be retryable: it is the request's fault, not the member's", status)
		}
	}
	// Go's own 401 is above; 400 and 422 are the two the gateway maps from
	// request-shaped upstream answers.
	if retryableStatus(0) {
		t.Fatal("a zero status must not be retryable")
	}
}

func TestRetryableClassNamesOnlyClassesAnotherMemberMightChange(t *testing.T) {
	retryable := []string{"upstream_connection", "unexpected_stream_content_type", "stream_close", "http_429"}
	for _, class := range retryable {
		if !retryableClass(class) {
			t.Fatalf("class %q must be retryable", class)
		}
	}
	// Every class the gateway records for a request-shaped answer. A new one only
	// becomes retryable by editing this list on purpose.
	refused := []string{
		"http_400", "http_401", "http_403", "http_404", "http_422",
		"invalid_request", "stream_usage_without_terminator", "",
	}
	for _, class := range refused {
		if retryableClass(class) {
			t.Fatalf("class %q must not be retryable: another member would answer the same", class)
		}
	}
}
