package provider

import (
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
