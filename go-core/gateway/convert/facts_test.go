package convert

import (
	"testing"

	"agentisland.local/core/gateway"
)

// TestRequestFactsReadWhatTheBodyCarries pins the three facts this surface can
// really see, per protocol, and that the ones it cannot see stay unknown.
func TestRequestFactsReadWhatTheBodyCarries(t *testing.T) {
	cases := []struct {
		name   string
		proto  gateway.Protocol
		body   string
		image  bool
		turns  uint32
		needle string
	}{
		{
			"chat text", gateway.ProtocolChat,
			`{"model":"m","messages":[{"role":"user","content":"draw a cat"},{"role":"assistant","content":"ok"}]}`,
			false, 2, "draw a cat",
		},
		{
			"chat image part", gateway.ProtocolChat,
			`{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"what is this"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}}]}]}`,
			true, 1, "what is this",
		},
		{
			"messages image block", gateway.ProtocolMessages,
			`{"model":"m","max_tokens":8,"messages":[{"role":"user","content":[{"type":"text","text":"look"},{"type":"image","source":{"type":"base64","data":"AAAA"}}]}]}`,
			true, 1, "look",
		},
		{
			"responses string input", gateway.ProtocolResponses,
			`{"model":"m","input":"hello there"}`,
			false, 1, "hello there",
		},
		{
			"responses image item", gateway.ProtocolResponses,
			`{"model":"m","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"see"},{"type":"input_image","image_url":"data:image/png;base64,AAAA"}]}]}`,
			true, 1, "see",
		},
		{
			"gemini inline data", gateway.ProtocolGemini,
			`{"contents":[{"role":"user","parts":[{"text":"check"},{"inlineData":{"mimeType":"image/png","data":"AAAA"}}]}]}`,
			true, 1, "check",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			facts, err := RequestFacts(tc.proto, []byte(tc.body))
			if err != nil {
				t.Fatalf("facts: %v", err)
			}
			if facts.HasImage == nil || *facts.HasImage != tc.image {
				t.Fatalf("has_image: %v, want %t", facts.HasImage, tc.image)
			}
			if facts.ContextTurns == nil || *facts.ContextTurns != tc.turns {
				t.Fatalf("turns: %v, want %d", facts.ContextTurns, tc.turns)
			}
			if facts.Context == nil || !contains(*facts.Context, tc.needle) {
				t.Fatalf("context: %v, want %q", facts.Context, tc.needle)
			}
			// Facts this surface cannot observe must stay unknown, not guessed.
			if facts.Project != nil || facts.TouchedPath != nil || facts.LocalMinutes != nil {
				t.Fatalf("unobservable facts must stay nil: %+v", facts)
			}
		})
	}
}

// TestRequestFactsBoundTheText keeps a huge prompt from being held in memory
// just to answer a substring condition.
func TestRequestFactsBoundTheText(t *testing.T) {
	long := ""
	for i := 0; i < 4000; i++ {
		long += "abcdefgh"
	}
	body := `{"model":"m","messages":[{"role":"user","content":"` + long + `"}]}`
	facts, err := RequestFacts(gateway.ProtocolChat, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if facts.Context == nil || len(*facts.Context) > maxFactText {
		t.Fatalf("text must be bounded: %d", len(*facts.Context))
	}
}

// TestRequestFactsRejectUnreadableBody keeps a malformed body from silently
// producing "no image, no text", which would route as if the request were empty.
func TestRequestFactsRejectUnreadableBody(t *testing.T) {
	if _, err := RequestFacts(gateway.ProtocolChat, []byte("not json")); err == nil {
		t.Fatal("a malformed body must be reported, not read as empty facts")
	}
	if _, err := RequestFacts(gateway.Protocol("bogus"), []byte("{}")); err == nil {
		t.Fatal("a protocol without a fact reader must be reported")
	}
}

func contains(haystack, needle string) bool {
	return len(needle) == 0 || indexOf(haystack, needle) >= 0
}
