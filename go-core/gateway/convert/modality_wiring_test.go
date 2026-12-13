package convert

import (
	"errors"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

// The modality matrix existed, was tested, and had no production caller:
// gateway.RefuseModality, ModalityMatrix and LookupModality were referenced
// only from modality_test.go. CheckTarget asked about capabilities and never
// about content, so a request carrying a kind the target cannot re-emit was
// accepted and the content dropped with nobody told.
//
// Writing a case for this is not as simple as it looks. Under today's matrix
// every protocol supports text and image, so a check that only verifies
// "an image passes" passes equally well when the modality loop is deleted --
// it was deleted, and the whole package stayed green. The case below therefore
// uses a kind the matrix marks unknown, which only a real lookup can refuse.
func TestCheckTargetAsksTheModalityMatrix(t *testing.T) {
	// A part whose type the IR has no field for is exactly the shape the matrix
	// answers "unknown" to. If CheckTarget does not consult the matrix, this
	// request passes for every protocol and the content silently disappears.
	request := Request{Model: "m", Messages: []Message{{Role: "user", Parts: []Part{{Type: "video"}}}}}
	modalities := request.UsedModalities()
	if !containsModality(modalities, gateway.Modality("video")) {
		t.Fatalf("an unknown part kind must still be reported as content the request uses, got %v", modalities)
	}
	for _, target := range gateway.AllProtocols() {
		err := request.CheckTarget(target)
		if !errors.Is(err, ErrUnsupported) {
			t.Fatalf("an unknown content kind must be refused for %s, got %v", target, err)
		}
		if !strings.Contains(err.Error(), "video") {
			t.Fatalf("the refusal must name the content kind: %v", err)
		}
	}
}

// The positive control: a request whose content every protocol can carry must
// not be refused. Without it the case above would pass for a CheckTarget that
// refuses everything.
func TestCheckTargetAcceptsContentEveryProtocolCarries(t *testing.T) {
	request := Request{
		Model: "m",
		Messages: []Message{{Role: "user", Parts: []Part{
			{Type: "text", Text: "这是什么"},
			{Type: "image", ImageURL: "data:image/png;base64,AAAA"},
		}}},
	}
	if got := request.UsedModalities(); len(got) != 2 {
		t.Fatalf("a request with a picture uses two kinds, got %v", got)
	}
	for _, target := range gateway.AllProtocols() {
		if err := request.CheckTarget(target); err != nil {
			t.Fatalf("an image may travel to %s: %v", target, err)
		}
	}
}

func containsModality(modalities []gateway.Modality, wanted gateway.Modality) bool {
	for _, modality := range modalities {
		if modality == wanted {
			return true
		}
	}
	return false
}
