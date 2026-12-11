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
	// Rerank and tasks are registered but not served. The table below deliberately
	// carries families this build does not serve: "unknown" and "not implemented"
	// are different answers, and only one of them is a local refusal with a reason.
	// Leaving these two out of the table entirely would write "does not exist"
	// where the truth is "we have no contract for it yet".
	EndpointRerank Endpoint = "rerank"
	EndpointTasks  Endpoint = "tasks"
)

// EndpointShape is the byte shape on one side of an endpoint call. A multipart
// request, a binary reply and a plain-text reply are not JSON: treating any of
// them as JSON would rewrite bytes the upstream needs verbatim, or refuse an
// answer the client asked for by name.
type EndpointShape string

const (
	EndpointShapeJSON      EndpointShape = "json"
	EndpointShapeMultipart EndpointShape = "multipart"
	EndpointShapeBinary    EndpointShape = "binary"
	EndpointShapeText      EndpointShape = "text"
)

// AllEndpointShapes returns the shapes the ingress and the reply writers
// implement, in table order. A family that declares a shape outside this list
// would be claiming an implementation that does not exist.
func AllEndpointShapes() []EndpointShape {
	return []EndpointShape{EndpointShapeJSON, EndpointShapeMultipart, EndpointShapeBinary, EndpointShapeText}
}

// EndpointUsageKind says how a reply states its accounting. "none" means the
// endpoint does not report token usage at all; it never means zero tokens.
type EndpointUsageKind string

const (
	EndpointUsagePrompt EndpointUsageKind = "prompt"
	EndpointUsageTokens EndpointUsageKind = "tokens"
	// EndpointUsageImages counts the pictures in a reply's data array, and
	// still reads a usage envelope when the upstream sends one: an image
	// endpoint may be billed per picture, per token, or both, and a build that
	// only understood one of the two would report a partial bill as complete.
	EndpointUsageImages EndpointUsageKind = "images"
	// EndpointUsageCharacters counts the characters of the text a speech
	// request asked to synthesize. It is read from the request because the
	// reply is audio bytes: there is no envelope to read, and the input text is
	// the quantity speech is billed by.
	EndpointUsageCharacters EndpointUsageKind = "characters"
	EndpointUsageNone       EndpointUsageKind = "none"
)

// EndpointSpec is the single source of truth for one endpoint family: its
// client path, its upstream path, the shapes on both sides, the ceilings it
// declares, and whether this build actually serves it. An unimplemented family
// carries a reason, so a caller gets a named refusal instead of a 404 that
// looks like a typo.
//
// Replies is a set rather than one shape because one family's reply shape
// genuinely depends on a request field: an audio transcription answers a JSON
// envelope for response_format=json and the same words as content for
// response_format=text. Declaring only the first would make the second look
// malformed and turn a correct reply into a 502.
type EndpointSpec struct {
	Name         Endpoint
	HTTPPath     string
	UpstreamPath string
	Request      EndpointShape
	// Replies lists the shapes this family may answer. Every entry has to be
	// one AllEndpointShapes reports as implemented.
	Replies []EndpointShape
	// ReplyFormatField names the request field that selects among Replies.
	// Empty means the family has exactly one reply shape.
	ReplyFormatField string
	// ReplyFormats maps the values of ReplyFormatField to a reply shape. The
	// empty key is the value a request has when the field is absent, which is
	// the documented default and therefore a fact, not a guess.
	ReplyFormats map[string]EndpointShape
	Modality     Modality
	Usage        EndpointUsageKind
	// MaxRequest bounds the request body this family accepts, in bytes. It is
	// declared per family instead of shared with the conversation ingress
	// because the documented limits differ by an order of magnitude: an image
	// edit carries a picture under 50 MB while a chat turn is a few kilobytes.
	// A shared small ceiling would refuse requests the upstream documents as
	// legal, and a shared large one would let a chat turn buffer 64 MB.
	MaxRequest int64
	// MaxReply bounds the reply body, in bytes. An image family may answer a
	// base64 payload, which is why it is not the conversation ceiling either.
	MaxReply  int64
	Supported bool
	Reason    string
}

// ReplyShapeFor picks the reply shape for a request whose format field carried
// format. The second result is false when this build does not know the value:
// the caller refuses such a request before sending it, because a reply whose
// shape cannot be classified can only be mangled or refused after the upstream
// has already done and billed the work.
func (s EndpointSpec) ReplyShapeFor(format string) (EndpointShape, bool) {
	if s.ReplyFormatField == "" {
		if len(s.Replies) == 1 {
			return s.Replies[0], true
		}
		return "", false
	}
	shape, ok := s.ReplyFormats[format]
	return shape, ok
}

// DeclaresReply reports whether shape is one of the shapes this family
// declares. It is what keeps a reply writer from handling a shape the table
// never promised.
func (s EndpointSpec) DeclaresReply(shape EndpointShape) bool {
	for _, declared := range s.Replies {
		if declared == shape {
			return true
		}
	}
	return false
}

// AllEndpoints returns the families in table order. The table deliberately
// includes families this build does not serve: "unknown" and "not
// implemented" are different answers, and only one of them is a local refusal
// with a reason.
func AllEndpoints() []EndpointSpec {
	const (
		// textCeiling is the conversation ingress ceiling, repeated here so the
		// table states its own numbers instead of borrowing another surface.
		textCeiling int64 = 16 << 20
		// imageCeiling admits one documented 50 MB image plus the text fields
		// around it, and still bounds what the gateway buffers.
		imageCeiling int64 = 64 << 20
		// audioCeiling admits the documented 25 MB audio upload plus its fields.
		audioCeiling int64 = 32 << 20
		// mediaReplyCeiling admits a base64 image payload, which is megabytes
		// rather than kilobytes.
		mediaReplyCeiling int64 = 32 << 20
	)
	return []EndpointSpec{
		{
			Name: EndpointImagesGenerations, HTTPPath: "/v1/images/generations", UpstreamPath: "/images/generations",
			Request: EndpointShapeJSON, Replies: []EndpointShape{EndpointShapeJSON},
			Modality: ModalityImage, Usage: EndpointUsageImages,
			MaxRequest: textCeiling, MaxReply: mediaReplyCeiling, Supported: true,
		},
		{
			Name: EndpointEmbeddings, HTTPPath: "/v1/embeddings", UpstreamPath: "/embeddings",
			Request: EndpointShapeJSON, Replies: []EndpointShape{EndpointShapeJSON},
			Modality: ModalityEmbedding, Usage: EndpointUsagePrompt,
			MaxRequest: textCeiling, MaxReply: mediaReplyCeiling, Supported: true,
		},
		{
			Name: EndpointAudioSpeech, HTTPPath: "/v1/audio/speech", UpstreamPath: "/audio/speech",
			Request: EndpointShapeJSON, Replies: []EndpointShape{EndpointShapeBinary},
			Modality: ModalityAudio, Usage: EndpointUsageCharacters,
			MaxRequest: textCeiling, MaxReply: mediaReplyCeiling, Supported: true,
		},
		{
			Name: EndpointImagesEdits, HTTPPath: "/v1/images/edits", UpstreamPath: "/images/edits",
			Request: EndpointShapeMultipart, Replies: []EndpointShape{EndpointShapeJSON},
			Modality: ModalityImage, Usage: EndpointUsageImages,
			MaxRequest: imageCeiling, MaxReply: mediaReplyCeiling, Supported: true,
		},
		{
			Name: EndpointAudioTranscriptions, HTTPPath: "/v1/audio/transcriptions", UpstreamPath: "/audio/transcriptions",
			Request: EndpointShapeMultipart,
			// json and verbose_json answer an envelope; text, srt, vtt and
			// diarized_json are documented values too, and the first three
			// answer the words themselves as content.
			Replies:          []EndpointShape{EndpointShapeJSON, EndpointShapeText},
			ReplyFormatField: "response_format",
			ReplyFormats: map[string]EndpointShape{
				"":              EndpointShapeJSON,
				"json":          EndpointShapeJSON,
				"verbose_json":  EndpointShapeJSON,
				"diarized_json": EndpointShapeJSON,
				"text":          EndpointShapeText,
				"srt":           EndpointShapeText,
				"vtt":           EndpointShapeText,
			},
			Modality: ModalityAudio, Usage: EndpointUsageNone,
			MaxRequest: audioCeiling, MaxReply: textCeiling, Supported: true,
		},
		{
			Name: EndpointAudioTranslations, HTTPPath: "/v1/audio/translations", UpstreamPath: "/audio/translations",
			Request: EndpointShapeMultipart,
			// Same shape contract as transcriptions. The upstream marks the
			// family deprecated with a shutdown date; that is the operator's
			// decision to make, not a reason for this table to deny the path.
			Replies:          []EndpointShape{EndpointShapeJSON, EndpointShapeText},
			ReplyFormatField: "response_format",
			ReplyFormats: map[string]EndpointShape{
				"":             EndpointShapeJSON,
				"json":         EndpointShapeJSON,
				"verbose_json": EndpointShapeJSON,
				"text":         EndpointShapeText,
				"srt":          EndpointShapeText,
				"vtt":          EndpointShapeText,
			},
			Modality: ModalityAudio, Usage: EndpointUsageNone,
			MaxRequest: audioCeiling, MaxReply: textCeiling, Supported: true,
		},
		// Registered, not served. Both carry Supported false and a reason, so a
		// caller gets a named refusal instead of a 404 that looks like a typo.
		// No reply shape is declared because guessing one would tell a reply
		// writer to mangle a body nobody has a contract for; MaxRequest and
		// MaxReply are zero for the same reason -- there is no documented ceiling
		// to state, and inventing one would be a number with no source.
		{
			Name: EndpointRerank, HTTPPath: "/v1/rerank", UpstreamPath: "/rerank",
			Request: EndpointShapeJSON, Modality: ModalityText, Usage: EndpointUsageNone,
			Supported: false,
			Reason:    "上游没有 rerank 的稳定契约（请求与回复形状、用量口径均未定），本构建不猜形状，登记为不支持",
		},
		{
			Name: EndpointTasks, HTTPPath: "/v1/tasks", UpstreamPath: "/tasks",
			Request: EndpointShapeJSON, Modality: ModalityText, Usage: EndpointUsageNone,
			Supported: false,
			Reason:    "上游没有 tasks 的稳定契约（请求与回复形状、用量口径均未定），本构建不猜形状，登记为不支持",
		},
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
