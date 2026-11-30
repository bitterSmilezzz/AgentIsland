// Package gateway ports the model gateway decision rules from the Rust
// implementation: the four-protocol compatibility matrix (GW-03), the routing
// group strategies (GW-04), condition and intent routing (GW-05), and the
// retry and fallback taxonomy (GW-06).
//
// The Rust implementation is archived (ADR 0046), so it is no longer a live
// reference: the fixtures it generated are frozen in testdata/ and are the only
// external oracle. A rule is checked against those bytes, and a fixture may not
// be regenerated — changing one changes the judgement, which is why it is a
// reviewed decision rather than a test update.
package gateway

// Protocol is one of the four model protocol shapes.
type Protocol string

// The four protocols, in the order the matrix renders them.
const (
	ProtocolChat      Protocol = "chat"
	ProtocolResponses Protocol = "responses"
	ProtocolMessages  Protocol = "messages"
	ProtocolGemini    Protocol = "gemini"
)

// AllProtocols returns the four protocols in matrix order.
func AllProtocols() []Protocol {
	return []Protocol{ProtocolChat, ProtocolResponses, ProtocolMessages, ProtocolGemini}
}

// Capability is a model protocol capability dimension.
type Capability string

// The five capability dimensions.
const (
	CapabilityStreaming Capability = "streaming"
	CapabilityTools     Capability = "tools"
	CapabilityReasoning Capability = "reasoning"
	CapabilityUsage     Capability = "usage"
	CapabilityCancel    Capability = "cancel"
)

// AllCapabilities returns the five capabilities in matrix order.
func AllCapabilities() []Capability {
	return []Capability{
		CapabilityStreaming,
		CapabilityTools,
		CapabilityReasoning,
		CapabilityUsage,
		CapabilityCancel,
	}
}

// Support is the state of one matrix cell. Unknown is a third answer, not a
// synonym for unsupported.
type Support string

// The three support states.
const (
	SupportSupported   Support = "supported"
	SupportUnsupported Support = "unsupported"
	SupportUnknown     Support = "unknown"
)

// Usable reports whether the capability can be relied on. Unknown is not
// usable: a caller would otherwise write code against a support that was
// never verified and fail silently.
func (s Support) Usable() bool {
	return s == SupportSupported
}

// MatrixRow is one cell of the compatibility matrix.
type MatrixRow struct {
	Protocol   Protocol   `json:"protocol"`
	Capability Capability `json:"capability"`
	Support    Support    `json:"support"`
}

// Matrix returns the compatibility matrix. The matrix is data, not a
// computation: two calls must return the same rows.
func Matrix() []MatrixRow {
	protocols := AllProtocols()
	capabilities := AllCapabilities()
	rows := make([]MatrixRow, 0, len(protocols)*len(capabilities))
	for _, protocol := range protocols {
		for _, capability := range capabilities {
			rows = append(rows, MatrixRow{
				Protocol:   protocol,
				Capability: capability,
				Support:    lookup(protocol, capability),
			})
		}
	}
	return rows
}

// Lookup returns the support state of one cell. A combination outside the
// matrix reports unknown rather than guessing.
func Lookup(protocol Protocol, capability Capability) Support {
	return lookup(protocol, capability)
}

func lookup(protocol Protocol, capability Capability) Support {
	switch protocol {
	case ProtocolChat:
		switch capability {
		case CapabilityStreaming, CapabilityTools, CapabilityUsage, CapabilityCancel:
			return SupportSupported
		case CapabilityReasoning:
			return SupportUnsupported
		}
	case ProtocolResponses, ProtocolMessages:
		return SupportSupported
	case ProtocolGemini:
		switch capability {
		case CapabilityStreaming, CapabilityTools, CapabilityUsage, CapabilityCancel:
			return SupportSupported
		case CapabilityReasoning:
			return SupportUnknown
		}
	}
	return SupportUnknown
}
