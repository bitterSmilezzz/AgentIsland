package gateway

import (
	"strings"
	"testing"
)

// TestModalityMatrixIsTotalAndStable pins the matrix shape: every protocol ×
// modality cell exists, and two calls agree.
func TestModalityMatrixIsTotalAndStable(t *testing.T) {
	first := ModalityMatrix()
	if len(first) != len(AllProtocols())*len(AllModalities()) {
		t.Fatalf("cells: %d", len(first))
	}
	second := ModalityMatrix()
	if len(first) != len(second) {
		t.Fatal("the matrix must be stable")
	}
	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("cell %d changed between calls", i)
		}
	}
}

// TestTextAndImageAreSupportedEverywhere pins the two modalities the IR can
// actually carry today.
func TestTextAndImageAreSupportedEverywhere(t *testing.T) {
	for _, protocol := range AllProtocols() {
		for _, modality := range []Modality{ModalityText, ModalityImage} {
			support, reason := LookupModality(protocol, modality)
			if !support.Usable() {
				t.Fatalf("%s/%s must be usable, got %s (%s)", protocol, modality, support, reason)
			}
			if reason != "" {
				t.Fatalf("a supported cell has nothing to explain: %s", reason)
			}
		}
	}
}

// TestUnimplementedModalitiesAreUnknownNotSupported is the trap: claiming
// support for audio or files would let a caller write code against a
// re-emission that does not exist.
func TestUnimplementedModalitiesAreUnknownNotSupported(t *testing.T) {
	for _, protocol := range AllProtocols() {
		for _, modality := range []Modality{ModalityAudio, ModalityFile, ModalityEmbedding} {
			_, reason := LookupModality(protocol, modality)
			if reason == "" {
				t.Fatalf("%s/%s must carry a reason", protocol, modality)
			}
			support, _ := LookupModality(protocol, modality)
			if support.Usable() {
				t.Fatalf("%s/%s must not be usable", protocol, modality)
			}
		}
	}
}

// TestUnknownModalityIsUnknown keeps an unlisted modality from reading as fine.
func TestUnknownModalityIsUnknown(t *testing.T) {
	support, reason := LookupModality(ProtocolChat, Modality("video"))
	if support.Usable() || reason == "" {
		t.Fatalf("an unlisted modality must be unknown with a reason: %s %s", support, reason)
	}
}

// TestRefuseModalityNamesTheImpossibleCombination pins that a modality the
// target cannot carry is refused by name, not silently dropped.
func TestRefuseModalityNamesTheImpossibleCombination(t *testing.T) {
	for _, protocol := range AllProtocols() {
		if err := RefuseModality(ProtocolChat, protocol, ModalityImage); err != nil {
			t.Fatalf("image must travel to %s: %v", protocol, err)
		}
		err := RefuseModality(ProtocolChat, protocol, ModalityAudio)
		refusal, ok := err.(*ModalityRefusal)
		if !ok {
			t.Fatalf("audio to %s must be refused by type, got %v", protocol, err)
		}
		if refusal.Protocol != protocol || refusal.Modality != ModalityAudio {
			t.Fatalf("the refusal must name both sides: %+v", refusal)
		}
		if !strings.Contains(refusal.Error(), string(protocol)) {
			t.Fatalf("the message must name the protocol: %s", refusal.Error())
		}
	}
}

// TestRefuseModalityAllowsTextEverywhere keeps text from being refused anywhere.
func TestRefuseModalityAllowsTextEverywhere(t *testing.T) {
	for _, protocol := range AllProtocols() {
		if err := RefuseModality(protocol, protocol, ModalityText); err != nil {
			t.Fatalf("text must travel to %s: %v", protocol, err)
		}
	}
}
