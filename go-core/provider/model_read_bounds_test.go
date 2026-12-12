package provider

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// GW-02: the model read is bounded and refuses redirects.
//
// Both branches existed in getJSON but neither was asserted: the body limit is
// what keeps a hostile or misconfigured endpoint from filling memory through a
// single manual GET, and the redirect refusal is what keeps the bearer header on
// the host the user declared. A read that silently followed a 302 would hand the
// secret to a host the user never named, so the refusal is a security property,
// not a convenience.

func modelReadProfileFor(server string) CodexProfile {
	return CodexProfile{
		ID: "tier", Name: "Tier", Model: "m", ProviderID: "p", ProviderName: "P",
		BaseURL: server + "/v1", EnvKey: "FIXTURE_KEY", WireAPI: "responses",
	}
}

func TestGetJSONRefusesAnOversizedBody(t *testing.T) {
	// One byte over the limit must be refused, and the error must say why: "the
	// response was too large" is a different answer from "the service was down".
	payload := strings.Repeat("x", maxModelBodyBytes+1)
	var sent string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(payload))
	}))
	defer server.Close()

	_, err := getJSON(server.URL, "secret-value")
	if err == nil {
		t.Fatal("an oversized body must be refused")
	}
	read, ok := err.(ReadError)
	if !ok || read.Code != "too_large" {
		t.Fatalf("error = %#v, want code too_large", err)
	}
	if sent != "Bearer secret-value" {
		t.Fatalf("the request must still carry the declared bearer, got %q", sent)
	}
}

func TestGetJSONAcceptsABodyAtTheLimit(t *testing.T) {
	// The boundary is the boundary: exactly at the cap must still parse, or a limit
	// off by one would silently refuse every realistic list.
	payload := strings.Repeat("x", maxModelBodyBytes)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(payload))
	}))
	defer server.Close()

	body, err := getJSON(server.URL, "secret-value")
	if err != nil {
		t.Fatalf("a body at the limit must be accepted: %v", err)
	}
	if len(body) != maxModelBodyBytes {
		t.Fatalf("body = %d bytes, want %d", len(body), maxModelBodyBytes)
	}
}

func TestGetJSONRefusesToFollowARedirect(t *testing.T) {
	// A redirect would move the bearer header to a host the user never declared.
	// The refusal must be classified as its own case so the message can tell the
	// operator to enter the final address.
	var leaked string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("Authorization")
	}))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer server.Close()

	_, err := getJSON(server.URL, "secret-value")
	if err == nil {
		t.Fatal("a redirect must be refused, not followed")
	}
	read, ok := err.(ReadError)
	if !ok || read.Code != "redirect" {
		t.Fatalf("error = %#v, want code redirect", err)
	}
	if leaked != "" {
		t.Fatalf("the bearer reached the redirect target: %q", leaked)
	}
}

// GW-02: the list itself is bounded, and the two counts say different things.
//
// Both branches existed in ParseModelList and neither was asserted: deleting the
// 4096-entry ceiling, or deleting the 200-entry truncation together with its
// Truncated flag, left `go test ./provider/` green. The ceiling is what stops a
// hostile list from costing quadratic work before it is refused at all; the 200
// cap is a display budget, so it must not throw away the real Total: reporting
// Total 200 for a 500-entry list would make the UI's "displaying the first 200"
// line invisible exactly when it matters.

func TestParseModelListRefusesMoreThanTheEntryCeiling(t *testing.T) {
	// One entry over the ceiling must be refused, and the refusal must name the
	// count: "too many models" is a different answer from "the format is wrong".
	// The payload stays far below the 512 KB body cap, so the call fails here and
	// not on the transport limit.
	payload := modelPayload(fixtureModelIDs(maxListEntries + 1)...)
	if len(payload) >= maxModelBodyBytes {
		t.Fatalf("the fixture must be under the body cap to reach the entry check, got %d bytes", len(payload))
	}
	_, err := ParseModelList([]byte(payload), 1, "")
	if err == nil {
		t.Fatal("a list past the entry ceiling must be refused")
	}
	if !strings.Contains(err.Error(), "数量超过读取上限") {
		t.Fatalf("error = %q, want the count ceiling named", err.Error())
	}
}

func TestParseModelListAcceptsExactlyTheEntryCeiling(t *testing.T) {
	// The boundary is the boundary. At the ceiling the list is accepted and
	// truncated for display; an off-by-one ceiling would reject the largest
	// realistic single-endpoint catalogue.
	payload := modelPayload(fixtureModelIDs(maxListEntries)...)
	if len(payload) >= maxModelBodyBytes {
		t.Fatalf("the fixture must be under the body cap, got %d bytes", len(payload))
	}
	list, err := ParseModelList([]byte(payload), 1, "")
	if err != nil {
		t.Fatalf("a list at the ceiling must be accepted: %v", err)
	}
	if list.Total != maxListEntries {
		t.Fatalf("total = %d, want %d", list.Total, maxListEntries)
	}
	if len(list.Models) != maxDisplayedModels || !list.Truncated {
		t.Fatalf("displayed = %d truncated = %v, want %d and true",
			len(list.Models), list.Truncated, maxDisplayedModels)
	}
	if list.Models[0] != fixtureModelName(0) {
		t.Fatalf("the displayed slice must be the sorted head, got %q", list.Models[0])
	}
}

func TestParseModelListKeepsTheRealTotalWhenItTruncates(t *testing.T) {
	// Total and len(Models) must disagree here on purpose. If Total were computed
	// after the cut it would read 200, the UI's "displaying 200" suffix would
	// disappear, and the operator would be told they saw the whole catalogue.
	count := maxDisplayedModels + 37
	payload := modelPayload(fixtureModelIDs(count)...)
	list, err := ParseModelList([]byte(payload), 7, "")
	if err != nil {
		t.Fatalf("a list inside the ceiling must be accepted: %v", err)
	}
	if list.Total != count {
		t.Fatalf("total = %d, want the pre-truncation %d", list.Total, count)
	}
	if len(list.Models) != maxDisplayedModels {
		t.Fatalf("displayed = %d, want %d", len(list.Models), maxDisplayedModels)
	}
	if !list.Truncated {
		t.Fatal("Truncated must be true when the display budget cuts the list")
	}
	if list.CheckedAtMS != 7 {
		t.Fatalf("checked_at_ms = %d, want the supplied clock", list.CheckedAtMS)
	}
}

func TestParseModelListSaysNotTruncatedAtTheDisplayBudget(t *testing.T) {
	// The other side of the same flag: a list of exactly the display budget is
	// complete, so the UI must not claim it is showing a prefix.
	payload := modelPayload(fixtureModelIDs(maxDisplayedModels)...)
	list, err := ParseModelList([]byte(payload), 1, "")
	if err != nil {
		t.Fatalf("a complete list must be accepted: %v", err)
	}
	if list.Total != maxDisplayedModels || len(list.Models) != maxDisplayedModels || list.Truncated {
		t.Fatalf("total = %d displayed = %d truncated = %v, want %d/%d/false",
			list.Total, len(list.Models), list.Truncated, maxDisplayedModels, maxDisplayedModels)
	}
}

// The two numbers are a contract with the page, not tuning knobs: the UI copy
// says "显示前200个" and the entry ceiling is what the operator is told when a
// service answers with an implausible catalogue. Pinning them as literals
// matters because every case above builds its payload from these constants —
// that is what makes them boundary tests, but it also means a constant changed
// to 1 would keep the whole file green while the page and the message drifted.
// The literal is the assertion; the comment above it is the reason.
func TestModelListBudgetsStayAtTheirPublishedValues(t *testing.T) {
	if maxListEntries != 4096 {
		t.Fatalf("entry ceiling = %d, want 4096", maxListEntries)
	}
	if maxDisplayedModels != 200 {
		t.Fatalf("display budget = %d, want 200 (the UI says 显示前200个)", maxDisplayedModels)
	}
}

// fixtureModelIDs builds names that sort in creation order, so the displayed
// slice can be checked against the head of the catalogue.
func fixtureModelIDs(count int) []string {
	ids := make([]string, 0, count)
	for index := 0; index < count; index++ {
		ids = append(ids, fixtureModelName(index))
	}
	return ids
}

func fixtureModelName(index int) string {
	return fmt.Sprintf("model-%05d", index)
}
