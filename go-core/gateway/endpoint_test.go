package gateway

import (
	"strings"
	"testing"
)

// TestEndpointTableIsConsistent pins the invariants the endpoint table has to
// keep. The table is the single source of truth for what this build serves, so
// an entry that claims support without a reason, or a family that shares a
// path with another, would make the refusal and the routing lie.
func TestEndpointTableIsConsistent(t *testing.T) {
	specs := AllEndpoints()
	if len(specs) == 0 {
		t.Fatal("no endpoints declared")
	}
	names := map[Endpoint]bool{}
	paths := map[string]bool{}
	for _, ep := range specs {
		if ep.Name == "" {
			t.Fatalf("endpoint without a name: %+v", ep)
		}
		if names[ep.Name] {
			t.Fatalf("duplicate endpoint name %q", ep.Name)
		}
		names[ep.Name] = true
		if ep.HTTPPath == "" || !strings.HasPrefix(ep.HTTPPath, "/v1/") {
			t.Fatalf("%s: client path %q", ep.Name, ep.HTTPPath)
		}
		if paths[ep.HTTPPath] {
			t.Fatalf("duplicate client path %q", ep.HTTPPath)
		}
		paths[ep.HTTPPath] = true
		if ep.UpstreamPath == "" {
			t.Fatalf("%s: no upstream path", ep.Name)
		}
		if !strings.HasPrefix(ep.HTTPPath, "/v1"+ep.UpstreamPath) {
			t.Fatalf("%s: client %q and upstream %q disagree", ep.Name, ep.HTTPPath, ep.UpstreamPath)
		}
		if ep.Request != EndpointShapeJSON && ep.Request != EndpointShapeMultipart {
			t.Fatalf("%s: request shape %q", ep.Name, ep.Request)
		}
		if ep.Reply != EndpointShapeJSON && ep.Reply != EndpointShapeBinary {
			t.Fatalf("%s: reply shape %q", ep.Name, ep.Reply)
		}
		if ep.Usage != EndpointUsagePrompt && ep.Usage != EndpointUsageTokens && ep.Usage != EndpointUsageNone {
			t.Fatalf("%s: usage kind %q", ep.Name, ep.Usage)
		}
		// An unsupported family must say why, and a supported one has nothing
		// to explain. Both halves matter: a silent unsupported entry would look
		// like an oversight, and a reason on a served entry would be stale text.
		if ep.Supported && ep.Reason != "" {
			t.Fatalf("%s: supported but carries a reason %q", ep.Name, ep.Reason)
		}
		if !ep.Supported && ep.Reason == "" {
			t.Fatalf("%s: unsupported without a reason", ep.Name)
		}
	}
}

// TestEndpointSupportedOnlyWhenShapesAreImplemented pins that no family claims
// support for a shape this build does not handle: multipart requests and
// binary requests have no implementation yet.
func TestEndpointSupportedOnlyWhenShapesAreImplemented(t *testing.T) {
	for _, ep := range AllEndpoints() {
		if !ep.Supported {
			continue
		}
		if ep.Request != EndpointShapeJSON {
			t.Fatalf("%s is served with an unimplemented request shape %q", ep.Name, ep.Request)
		}
	}
}

// TestEndpointAtPathFindsEachFamily pins that the client path resolves back to
// the family, and an unknown path resolves to nothing rather than to the first
// entry.
func TestEndpointAtPathFindsEachFamily(t *testing.T) {
	for _, ep := range AllEndpoints() {
		got, ok := EndpointAtPath(ep.HTTPPath)
		if !ok || got.Name != ep.Name {
			t.Fatalf("%q resolved to %q (ok=%v)", ep.HTTPPath, got.Name, ok)
		}
	}
	if _, ok := EndpointAtPath("/v1/chat/completions"); ok {
		t.Fatal("a conversation path was reported as an endpoint family")
	}
}

// TestLookupEndpointByName pins the stable-name lookup used by the registry
// documentation and by callers that do not go through HTTP.
func TestLookupEndpointByName(t *testing.T) {
	got, ok := LookupEndpoint(EndpointEmbeddings)
	if !ok {
		t.Fatal("embeddings not found")
	}
	if got.HTTPPath != "/v1/embeddings" || got.Usage != EndpointUsagePrompt {
		t.Fatalf("embeddings spec: %+v", got)
	}
	if _, ok := LookupEndpoint(Endpoint("nope")); ok {
		t.Fatal("an unknown name resolved")
	}
}
