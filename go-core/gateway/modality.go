package gateway

// Modality is a content kind a protocol may or may not carry.
//
// It is a separate axis from Capability on purpose. Capability answers "can this
// protocol do streaming or tools"; modality answers "can it carry a picture or a
// recording". Merging them would change the frozen 4×5 matrix that the archived
// Rust implementation is the oracle for, and changing that oracle is a decision
// with its own review, not something to slip in alongside a new feature.
type Modality string

// The modalities this gateway knows about.
const (
	ModalityText      Modality = "text"
	ModalityImage     Modality = "image"
	ModalityAudio     Modality = "audio"
	ModalityFile      Modality = "file"
	ModalityEmbedding Modality = "embedding"
)

// AllModalities returns the modalities in matrix order.
func AllModalities() []Modality {
	return []Modality{ModalityText, ModalityImage, ModalityAudio, ModalityFile, ModalityEmbedding}
}

// Matrix2Row is one cell of the modality matrix.
type Matrix2Row struct {
	Protocol Protocol
	Modality Modality
	Support  Support
	// Reason explains an unsupported or unknown cell in one phrase. A
	// supported cell has none: there is nothing to explain.
	Reason string
}

// ModalityMatrix returns what each protocol can carry.
//
// The answers are deliberately conservative. A modality is marked supported
// only when this gateway can both parse it and re-emit it in that protocol's
// documented shape; anything this build has not implemented is unknown rather
// than assumed.
func ModalityMatrix() []Matrix2Row {
	rows := make([]Matrix2Row, 0, len(AllProtocols())*len(AllModalities()))
	for _, protocol := range AllProtocols() {
		for _, modality := range AllModalities() {
			support, reason := modalityCell(protocol, modality)
			rows = append(rows, Matrix2Row{Protocol: protocol, Modality: modality, Support: support, Reason: reason})
		}
	}
	return rows
}

// LookupModality returns one cell. A combination outside the matrix is unknown,
// like every other unverified answer here.
func LookupModality(protocol Protocol, modality Modality) (Support, string) {
	for _, row := range ModalityMatrix() {
		if row.Protocol == protocol && row.Modality == modality {
			return row.Support, row.Reason
		}
	}
	return SupportUnknown, "not in the matrix"
}

func modalityCell(protocol Protocol, modality Modality) (Support, string) {
	switch modality {
	case ModalityText:
		// Every protocol carries text; there is nothing to explain.
		return SupportSupported, ""
	case ModalityImage:
		// The IR holds an image as a URL or a data URL, and all four protocols
		// document one of those two shapes. Audio and files are not in the IR at
		// all, which is why only this modality is supported today.
		return SupportSupported, ""
	case ModalityAudio, ModalityFile, ModalityEmbedding:
		return SupportUnknown, "no parsed IR field and no documented re-emission"
	}
	return SupportUnknown, "unknown modality"
}

// RefuseModality reports why a request cannot carry a modality to a protocol.
//
// It exists so an impossible combination is refused by name instead of losing
// content silently: a picture that cannot travel must be an error the caller
// sees, not a message that quietly arrives without it.
func RefuseModality(from, to Protocol, modality Modality) error {
	// The allow-list used to be `modality == ModalityText || modality ==
	// ModalityImage`. It answered the same as the matrix today and differed the
	// moment the matrix changed: marking image unknown for one protocol still
	// let an image through, because the shortcut never asked. Asking is the whole
	// point of having a matrix, so nothing is short-circuited here.
	support, _ := LookupModality(to, modality)
	if support.Usable() {
		return nil
	}
	return &ModalityRefusal{Protocol: to, Modality: modality}
}

// ModalityRefusal is the reason one modality cannot travel to a protocol.
type ModalityRefusal struct {
	Protocol Protocol
	Modality Modality
}

func (e *ModalityRefusal) Error() string {
	return "modality " + string(e.Modality) + " is not carried by " + string(e.Protocol)
}
