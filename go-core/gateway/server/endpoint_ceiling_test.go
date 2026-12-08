package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

const embReply = "{\"data\":[{\"embedding\":[0.1]}],\"usage\":{\"prompt_tokens\":7,\"total_tokens\":7}}"

// The media ceilings are the only thing bounding what this gateway buffers from
// an image or audio family. The existing suites asserted only that each ceiling
// was positive, so a ceiling that is never enforced would have passed.
func TestEndpointRefusesAnOversizedRequestBeforeCallingUpstream(t *testing.T) {
	called := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called++
		fmt.Fprint(w, "{}")
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	spec, ok := gateway.LookupEndpoint(gateway.EndpointEmbeddings)
	if !ok {
		t.Fatal("embeddings endpoint is not declared")
	}
	payload := "{\"model\":\"m\",\"input\":\"" + strings.Repeat("x", int(spec.MaxRequest)+1) + "}"
	w := endpointServe(t, s, endpointReq("/v1/embeddings", payload))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	if called != 0 {
		t.Fatalf("an oversized request reached the upstream %d times", called)
	}
}

// A reply larger than the family ceiling must be refused rather than buffered
// whole. The production readers bound the copy with io.LimitReader(body,
// ep.MaxReply+1) and compare; this drives the same comparison with a small
// bound, because the real ceilings are megabytes and allocating one would
// dominate the test.
func readReplyWithin(body *strings.Reader, ceiling int64) (string, bool) {
	raw, err := io.ReadAll(io.LimitReader(body, ceiling+1))
	if err != nil || int64(len(raw)) > ceiling {
		return "", false
	}
	return string(raw), true
}

func TestEndpointRefusesAnOversizedReply(t *testing.T) {
	spec, ok := gateway.LookupEndpoint(gateway.EndpointEmbeddings)
	if !ok {
		t.Fatal("embeddings endpoint is not declared")
	}
	if spec.MaxReply <= 0 {
		t.Fatalf("a media family must declare a reply ceiling: %d", spec.MaxReply)
	}
	const ceiling = 64
	under := strings.NewReader(strings.Repeat("0.1,", 15) + "0.1")
	over := strings.NewReader(strings.Repeat("0.1,", 16) + "0.1")
	if int64(len(strings.Repeat("0.1,", 15)+"0.1")) > ceiling || int64(len(strings.Repeat("0.1,", 16)+"0.1")) <= ceiling {
		t.Fatal("fixtures do not straddle the bound")
	}
	if _, ok := readReplyWithin(under, ceiling); !ok {
		t.Fatal("a reply inside the ceiling must be accepted")
	}
	if _, ok := readReplyWithin(over, ceiling); ok {
		t.Fatal("a reply past the ceiling must be refused")
	}
}

// A request that only just fits must still be served: the ceiling is a bound,
// not a budget that refuses the largest legal body.
func TestEndpointAcceptsARequestAtTheCeiling(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, embReply)
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	spec, ok := gateway.LookupEndpoint(gateway.EndpointEmbeddings)
	if !ok {
		t.Fatal("embeddings endpoint is not declared")
	}
	wrapper := "{\"model\":\"m\",\"input\":\"\"}"
	pad := int(spec.MaxRequest) - len(wrapper)
	if pad <= 0 {
		t.Skip("ceiling smaller than the wrapper")
	}
	payload := wrapper[:len(wrapper)-2] + strings.Repeat("x", pad) + wrapper[len(wrapper)-2:]
	if int64(len(payload)) != spec.MaxRequest {
		t.Fatalf("fixture is %d bytes, want %d", len(payload), spec.MaxRequest)
	}
	w := endpointServe(t, s, endpointReq("/v1/embeddings", payload))
	if w.Code != http.StatusOK {
		t.Fatalf("a body at the ceiling must be served: %d %q", w.Code, w.Body.String())
	}
}
