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
	implemented := map[EndpointShape]bool{}
	for _, shape := range AllEndpointShapes() {
		implemented[shape] = true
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
		if !implemented[ep.Request] {
			t.Fatalf("%s: request shape %q is not implemented", ep.Name, ep.Request)
		}
		if !ep.Supported {
			// A registered-but-unserved family states the opposite of a served one:
			// a reason, no reply shape and no ceiling. Declaring a shape would tell
			// a reply writer to mangle a body nobody has a contract for; a positive
			// ceiling would be a number with no source.
			if ep.Reason == "" {
				t.Fatalf("%s: unserved family must carry a reason", ep.Name)
			}
			if len(ep.Replies) != 0 {
				t.Fatalf("%s: unserved family must not declare a reply shape: %v", ep.Name, ep.Replies)
			}
			if ep.MaxRequest != 0 || ep.MaxReply != 0 {
				t.Fatalf("%s: unserved family must not declare ceilings: request=%d reply=%d", ep.Name, ep.MaxRequest, ep.MaxReply)
			}
			continue
		}
		if ep.Reason != "" {
			t.Fatalf("%s: a served family must not carry a refusal reason: %q", ep.Name, ep.Reason)
		}
		if len(ep.Replies) == 0 {
			t.Fatalf("%s: declares no reply shape", ep.Name)
		}
		for _, shape := range ep.Replies {
			if !implemented[shape] {
				t.Fatalf("%s: reply shape %q is not implemented", ep.Name, shape)
			}
			// A plain-text reply has no usage envelope, so a family that
			// declares token accounting cannot honour that promise on this
			// shape. Recording zero instead would claim a measurement nobody
			// made, which is why this is a table invariant and not a runtime
			// branch: the table must not describe a combination it cannot keep.
			if shape == EndpointShapeText && ep.Usage != EndpointUsageNone {
				t.Fatalf("%s: declares a text reply but token usage %q", ep.Name, ep.Usage)
			}
		}
		switch ep.Usage {
		case EndpointUsagePrompt, EndpointUsageTokens, EndpointUsageImages,
			EndpointUsageCharacters, EndpointUsageNone:
		default:
			t.Fatalf("%s: usage kind %q", ep.Name, ep.Usage)
		}
		if ep.Supported && (ep.MaxRequest <= 0 || ep.MaxReply <= 0) {
			t.Fatalf("%s: ceilings must be positive: request=%d reply=%d", ep.Name, ep.MaxRequest, ep.MaxReply)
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

// TestEndpointMultipartFamiliesAreServed pins the other half of the earlier
// rule: these three families were refused by name while multipart was
// unimplemented, and now that the ingress parses multipart the table must say
// so. Leaving them unsupported after implementing the parser would keep a
// working path answering 501 and make the reason text a lie.
func TestEndpointMultipartFamiliesAreServed(t *testing.T) {
	families := []Endpoint{EndpointImagesEdits, EndpointAudioTranscriptions, EndpointAudioTranslations}
	for _, name := range families {
		ep, ok := LookupEndpoint(name)
		if !ok {
			t.Fatalf("%s is not in the table", name)
		}
		if ep.Request != EndpointShapeMultipart {
			t.Fatalf("%s: request shape %q, expected multipart", name, ep.Request)
		}
		if !ep.Supported {
			t.Fatalf("%s: still refused (%q) although the multipart ingress exists", name, ep.Reason)
		}
	}
	// images/edits answers one shape: it has no response_format field. The two
	// audio families do, which is why they are the only ones needing the map.
	for _, name := range []Endpoint{EndpointAudioTranscriptions, EndpointAudioTranslations} {
		ep, _ := LookupEndpoint(name)
		if ep.ReplyFormatField != "response_format" {
			t.Fatalf("%s: reply format field %q", name, ep.ReplyFormatField)
		}
		if len(ep.ReplyFormats) < 2 {
			t.Fatalf("%s: reply format map does not distinguish shapes", name)
		}
	}
}

// TestEndpointReplyShapeFollowsTheRequest pins the contract the reply writer
// depends on: a documented value resolves to its shape, and a value this build
// does not know resolves to nothing at all rather than to the default. Answering
// an unknown format as JSON would hand the client a JSON body it did not ask
// for after the upstream had already billed the work.
func TestEndpointReplyShapeFollowsTheRequest(t *testing.T) {
	ep, ok := LookupEndpoint(EndpointAudioTranscriptions)
	if !ok {
		t.Fatal("transcriptions not in the table")
	}
	cases := []struct {
		format string
		want   EndpointShape
		ok     bool
	}{
		{"", EndpointShapeJSON, true},
		{"json", EndpointShapeJSON, true},
		{"verbose_json", EndpointShapeJSON, true},
		{"text", EndpointShapeText, true},
		{"srt", EndpointShapeText, true},
		{"vtt", EndpointShapeText, true},
		{"yaml", "", false},
	}
	for _, c := range cases {
		shape, ok := ep.ReplyShapeFor(c.format)
		if ok != c.ok || shape != c.want {
			t.Fatalf("format %q: got (%q, %v), want (%q, %v)", c.format, shape, ok, c.want, c.ok)
		}
	}
	// A family with one reply shape ignores the field entirely: images/edits
	// has no response_format, and inventing one would let a client select a
	// shape nothing implements.
	edits, _ := LookupEndpoint(EndpointImagesEdits)
	if shape, ok := edits.ReplyShapeFor("text"); !ok || shape != EndpointShapeJSON {
		t.Fatalf("images/edits resolved to (%q, %v)", shape, ok)
	}
}

// TestEndpointDeclaresReplyAcceptsOnlyDeclaredShapes pins the guard the reply
// writers use: a shape the family never promised has no writer.
func TestEndpointDeclaresReplyAcceptsOnlyDeclaredShapes(t *testing.T) {
	ep, _ := LookupEndpoint(EndpointAudioTranscriptions)
	if !ep.DeclaresReply(EndpointShapeText) {
		t.Fatal("transcriptions does not declare the text shape it documents")
	}
	if ep.DeclaresReply(EndpointShapeBinary) {
		t.Fatal("transcriptions declares a binary reply it never answers")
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

// GW-15 asks for rerank and tasks to be registered, not necessarily served.
// Both are in the table with Supported false and a reason, and this test pins
// the three properties that make the entry honest: the family is findable by
// name and by path, a call is refused locally rather than answered 404, and
// nothing in the entry claims an implementation (no reply shape, no ceiling).
func TestRerankAndTasksAreRegisteredAsUnserved(t *testing.T) {
	for _, name := range []Endpoint{EndpointRerank, EndpointTasks} {
		spec, found := LookupEndpoint(name)
		if !found {
			t.Fatalf("%s: erasing the row would write 'does not exist' where the truth is 'no contract'", name)
		}
		if spec.Supported {
			t.Fatalf("%s: must not claim to be served", name)
		}
		if spec.Reason == "" {
			t.Fatalf("%s: an unserved family owes the caller a reason", name)
		}
		if len(spec.Replies) != 0 || spec.MaxRequest != 0 || spec.MaxReply != 0 {
			t.Fatalf("%s: must not describe an implementation it does not have: %+v", name, spec)
		}
		// The path lookup is what the server uses to decide between "refuse with
		// a reason" and "404 looks like a typo". Both must resolve to a family.
		if byPath, found := EndpointAtPath(spec.HTTPPath); !found || byPath.Name != name {
			t.Fatalf("%s: path %q must resolve back to this family", name, spec.HTTPPath)
		}
	}
}
