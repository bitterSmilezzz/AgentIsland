package gateway

// Endpoint is one OpenAI-shaped endpoint family the loopback gateway can
// serve. It is a separate axis from Protocol: Protocol describes the four
// conversation wire formats this gateway converts between, while Endpoint
// describes the paths clients call for images, audio and embeddings. Merging
// the two would make a chat conversion rule decide whether a speech request
// is legal, which is not a decision that table was ever asked to make.
type Endpoint string

const (
	EndpointImagesGenerations   Endpoint = "images.generations"
	EndpointImagesEdits         Endpoint = "images.edits"
	EndpointAudioSpeech         Endpoint = "audio.speech"
	EndpointAudioTranscriptions Endpoint = "audio.transcriptions"
	EndpointAudioTranslations   Endpoint = "audio.translations"
	EndpointEmbeddings          Endpoint = "embeddings"
)

// EndpointShape is the byte shape on one side of an endpoint call. A multipart
// request and a binary reply are not JSON: treating either as one would
// rewrite bytes the upstream needs verbatim.
type EndpointShape string

const (
	EndpointShapeJSON      EndpointShape = "json"
	EndpointShapeMultipart EndpointShape = "multipart"
	EndpointShapeBinary    EndpointShape = "binary"
)

// EndpointUsageKind says how a reply states its accounting. "none" means the
// endpoint does not report token usage at all; it never means zero tokens.
type EndpointUsageKind string

const (
	EndpointUsagePrompt EndpointUsageKind = "prompt"
	EndpointUsageTokens EndpointUsageKind = "tokens"
	EndpointUsageNone   EndpointUsageKind = "none"
)

// EndpointSpec is the single source of truth for one endpoint family: its
// client path, its upstream path, both byte shapes and whether this build
// actually serves it. An unimplemented family carries a reason, so a caller
// gets a named refusal instead of a 404 that looks like a typo.
type EndpointSpec struct {
	Name         Endpoint
	HTTPPath     string
	UpstreamPath string
	Request      EndpointShape
	Reply        EndpointShape
	Modality     Modality
	Usage        EndpointUsageKind
	Supported    bool
	Reason       string
}

// AllEndpoints returns the families in table order. The table deliberately
// includes families this build does not serve: "unknown" and "not
// implemented" are different answers, and only one of them is a local refusal
// with a reason.
func AllEndpoints() []EndpointSpec {
	return []EndpointSpec{
		{Name: EndpointImagesGenerations, HTTPPath: "/v1/images/generations", UpstreamPath: "/images/generations", Request: EndpointShapeJSON, Reply: EndpointShapeJSON, Modality: ModalityImage, Usage: EndpointUsageTokens, Supported: true},
		{Name: EndpointEmbeddings, HTTPPath: "/v1/embeddings", UpstreamPath: "/embeddings", Request: EndpointShapeJSON, Reply: EndpointShapeJSON, Modality: ModalityEmbedding, Usage: EndpointUsagePrompt, Supported: true},
		{Name: EndpointAudioSpeech, HTTPPath: "/v1/audio/speech", UpstreamPath: "/audio/speech", Request: EndpointShapeJSON, Reply: EndpointShapeBinary, Modality: ModalityAudio, Usage: EndpointUsageNone, Supported: true},
		{Name: EndpointImagesEdits, HTTPPath: "/v1/images/edits", UpstreamPath: "/images/edits", Request: EndpointShapeMultipart, Reply: EndpointShapeJSON, Modality: ModalityImage, Usage: EndpointUsageNone,
			Reason: "multipart request bodies are not implemented; forwarding them verbatim would bypass JSON-aware redaction"},
		{Name: EndpointAudioTranscriptions, HTTPPath: "/v1/audio/transcriptions", UpstreamPath: "/audio/transcriptions", Request: EndpointShapeMultipart, Reply: EndpointShapeJSON, Modality: ModalityAudio, Usage: EndpointUsageNone,
			Reason: "multipart request bodies are not implemented; forwarding them verbatim would bypass JSON-aware redaction"},
		{Name: EndpointAudioTranslations, HTTPPath: "/v1/audio/translations", UpstreamPath: "/audio/translations", Request: EndpointShapeMultipart, Reply: EndpointShapeJSON, Modality: ModalityAudio, Usage: EndpointUsageNone,
			Reason: "multipart request bodies are not implemented; forwarding them verbatim would bypass JSON-aware redaction"},
	}
}

// LookupEndpoint returns one family by its stable name.
func LookupEndpoint(name Endpoint) (EndpointSpec, bool) {
	for _, ep := range AllEndpoints() {
		if ep.Name == name {
			return ep, true
		}
	}
	return EndpointSpec{}, false
}

// EndpointAtPath returns the family a client path names. An unknown path is
// not a family, and the caller answers 404 for it.
func EndpointAtPath(path string) (EndpointSpec, bool) {
	for _, ep := range AllEndpoints() {
		if ep.HTTPPath == path {
			return ep, true
		}
	}
	return EndpointSpec{}, false
}
