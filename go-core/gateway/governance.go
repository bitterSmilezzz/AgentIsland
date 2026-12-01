package gateway

import (
	"errors"
	"strings"
)

// Governance is the switchboard for transforms that can change a request or a
// reply on the way through. Every one of them is off unless declared, and each
// declares what it costs: a middleware that quietly rewrites traffic is worse
// than no middleware.
//
// The type is deliberately about declaration, not execution: the executor needs
// a request and a body, and the gateway decides where. What is pinned here is
// that nothing runs unless it was switched on, that the order is the operator's
// declaration order, and that a broken middleware is refused at load rather than
// at request time.
type Governance struct {
	// Enabled turns the whole governance plane on. False means every stage
	// below is skipped, whatever was declared.
	Enabled bool          `yaml:"enabled"`
	Stages  []StageConfig `yaml:"stages,omitempty"`
}

// StageConfig is one declared transform.
type StageConfig struct {
	// Name is the stable identifier used in the ledger and in a refusal.
	Name string `yaml:"name"`
	// Point is where it runs: "request" or "response".
	Point string `yaml:"point"`
	// Kind is what it does: "deny", "tag" or "truncate".
	Kind string `yaml:"kind"`
	// Pattern is the match value: a model name, a substring or a limit,
	// depending on Kind.
	Pattern string `yaml:"pattern,omitempty"`
	// Limit is the numeric bound for "truncate".
	Limit int `yaml:"limit,omitempty"`
	// Path is the dotted JSON field a "rewrite" sets, e.g. "stream_options.include_usage".
	Path string `yaml:"path,omitempty"`
	// Value is the JSON literal "rewrite" writes, e.g. "true" or "4096".
	Value string `yaml:"value,omitempty"`
	// OnError says what happens when a rewrite cannot be applied to this body.
	//
	// Empty means "refuse", which is the safe default: a request that a declared
	// stage could not shape must not quietly proceed as if the stage had run.
	// "skip" is the explicit opt-in for stages that only annotate traffic — the
	// body keeps its original shape, the request still goes through, and the
	// skip is recorded so it is never mistaken for a stage that applied.
	OnError string `yaml:"on_error,omitempty"`
}

// The governance stage points and kinds.
// MaxStageNameBytes bounds a stage name. The ledger stores it twice per
// attached label (as the label and as its "tagged_by:" value).
//
// MaxStagePatternBytes bounds a tag pattern, which becomes a label verbatim.
// Both are byte bounds because the capped thing is the encoded record: eight
// stages at their limits cost at most 8*(64+64+16) = 1152 bytes of tags on top
// of a ~500-byte record, still inside ledger.MaxRecordBytes.
const (
	MaxStageNameBytes    = 64
	MaxStagePatternBytes = 64
)

const (
	StageRequest  = "request"
	StageResponse = "response"

	// OnErrorRefuse is the default rewrite failure policy: the request is refused
	// because the declared stage could not run. The status is 500 rather than 4xx
	// because the mismatch is between configuration and traffic, not between the
	// caller and the gateway.
	OnErrorRefuse = "refuse"
	// OnErrorSkip forwards the body unmodified and records the skip. Only a
	// rewrite that merely annotates traffic is safe to declare this way: a stage
	// whose field the upstream needs would produce a request the upstream rejects
	// for a reason nobody can trace back to the configuration line.
	OnErrorSkip = "skip"

	KindDeny     = "deny"
	KindTag      = "tag"
	KindTruncate = "truncate"
	// KindRewrite sets one JSON field of a request body. It is the only kind
	// that changes what an upstream receives, so it is request-only: rewriting a
	// finished reply would have to rewrite a stream, and a stream is frames that
	// are already on the wire.
	KindRewrite = "rewrite"
)

// The governance refusal codes.
const (
	GovernanceUnknownPoint      = "unknown_stage_point"
	GovernanceUnknownKind       = "unknown_stage_kind"
	GovernanceBadRewriteOnError = "stage_bad_rewrite_on_error"
	GovernanceEmptyName         = "empty_stage_name"
	GovernanceDuplicateName     = "duplicate_stage_name"
	// The two size refusals exist because the ledger caps one record: a name
	// or label that cannot fit is refused at load, not per request.
	GovernanceLongName       = "stage_name_too_long"
	GovernanceLongPattern    = "tag_pattern_too_long"
	GovernanceMissingPattern = "stage_missing_pattern"
	GovernanceBadLimit       = "stage_bad_limit"
)

// GovernanceRefusal is the reason a governance block was rejected.
type GovernanceRefusal struct {
	Code string
	// Stage names the declared stage, never request content.
	Stage string
}

func (e *GovernanceRefusal) Error() string {
	if e.Stage == "" {
		return e.Code
	}
	return e.Code + ": " + e.Stage
}

// Stages validates the block and returns the stages that will run, in
// declaration order. When the plane is off the answer is empty: a declared but
// disabled stage must not run, and asking for the list must show that.
func (g Governance) ActiveStages() ([]StageConfig, error) {
	if !g.Enabled {
		return nil, nil
	}
	seen := make(map[string]bool, len(g.Stages))
	out := make([]StageConfig, 0, len(g.Stages))
	for _, stage := range g.Stages {
		name := strings.TrimSpace(stage.Name)
		if name == "" {
			return nil, &GovernanceRefusal{Code: GovernanceEmptyName}
		}
		if seen[name] {
			return nil, &GovernanceRefusal{Code: GovernanceDuplicateName, Stage: name}
		}
		// The name is written into the ledger, once per attached label and again
		// as its "tagged_by:" value. An unbounded name would push the record
		// past its size cap and the request would fail as "ledger unavailable".
		if len(name) > MaxStageNameBytes {
			return nil, &GovernanceRefusal{Code: GovernanceLongName, Stage: name}
		}
		seen[name] = true
		switch stage.Point {
		case StageRequest, StageResponse:
		default:
			return nil, &GovernanceRefusal{Code: GovernanceUnknownPoint, Stage: name}
		}
		switch stage.Kind {
		case KindDeny, KindTag:
			if strings.TrimSpace(stage.Pattern) == "" {
				return nil, &GovernanceRefusal{Code: GovernanceMissingPattern, Stage: name}
			}
			// A tag stage writes its pattern into the ledger as a label.
			if stage.Kind == KindTag && len(stage.Pattern) > MaxStagePatternBytes {
				return nil, &GovernanceRefusal{Code: GovernanceLongPattern, Stage: name}
			}
		case KindTruncate:
			if stage.Limit <= 0 {
				return nil, &GovernanceRefusal{Code: GovernanceBadLimit, Stage: name}
			}
		case KindRewrite:
			switch stage.OnError {
			case "", OnErrorRefuse, OnErrorSkip:
			default:
				return nil, &GovernanceRefusal{Code: GovernanceBadRewriteOnError, Stage: name}
			}
			// A rewrite edits a request body, so a response-point rewrite is
			// refused rather than accepted and skipped: a stage that is
			// configured but can never run is a broken switch, not a default.
			if stage.Point != StageRequest {
				return nil, &GovernanceRefusal{Code: GovernanceBadRewritePoint, Stage: name}
			}
			if _, err := PathSteps(stage.Path); err != nil {
				return nil, &GovernanceRefusal{Code: GovernanceBadRewritePath, Stage: name}
			}
			if _, err := RewriteLiteral(stage.Value); err != nil {
				return nil, &GovernanceRefusal{Code: GovernanceBadRewriteValue, Stage: name}
			}
		default:
			return nil, &GovernanceRefusal{Code: GovernanceUnknownKind, Stage: name}
		}
		out = append(out, stage)
	}
	return out, nil
}

// StageVerdict is what a stage decided about one request.
//
// Denied and TruncatedTo are deliberately different verdicts rather than one
// "changed something" flag. A refusal means nothing is sent; a truncation means
// something is sent, shorter. A caller that reads one as the other either
// forwards a request it should have refused or cuts a reply it should have
// passed.
type StageVerdict struct {
	// Name is the stage that decided.
	Name string
	// Denied means the request must not proceed.
	Denied bool
	// Tags are labels the stage attached.
	Tags []string
	// TruncatedTo is the byte limit the stage applied, 0 when it applied none.
	TruncatedTo int
}

// Apply runs the declared stages at one point over a model name and a body
// length. It is pure: it decides, the caller acts.
//
// A denied verdict stops the run at the first denying stage: later stages must
// not add tags to a request that was already refused, otherwise the reason in
// the ledger stops matching what would have happened.
//
// Truncation means different things at the two points, and the difference is
// not decoration:
//
//   - At the request point a body is JSON, a multipart part list or an SSE
//     frame sequence. Cutting it at a byte limit produces bytes that are not
//     that thing any more, so this function refuses oversized requests instead
//     of pretending to shrink them. The refusal is the honest reading of "this
//     stage declares a ceiling".
//   - At the response point the body is the finished answer. Truncating it is a
//     real, lossy operation the operator declared, so it is reported as one.
//
// A stage that declares no ceiling for its point never contributes a verdict.
func ApplyStages(stages []StageConfig, point, model string, bodyBytes int) []StageVerdict {
	out := make([]StageVerdict, 0, len(stages))
	for _, stage := range stages {
		if stage.Point != point {
			continue
		}
		switch stage.Kind {
		case KindDeny:
			if strings.Contains(model, stage.Pattern) {
				out = append(out, StageVerdict{Name: stage.Name, Denied: true})
				return out
			}
		case KindTag:
			if strings.Contains(model, stage.Pattern) {
				out = append(out, StageVerdict{Name: stage.Name, Tags: []string{stage.Pattern}})
			}
		case KindTruncate:
			if bodyBytes <= stage.Limit {
				continue
			}
			if point == StageRequest {
				// Refuse before anything is sent; never emit half a JSON body.
				out = append(out, StageVerdict{Name: stage.Name, Denied: true, TruncatedTo: stage.Limit})
				return out
			}
			out = append(out, StageVerdict{Name: stage.Name, TruncatedTo: stage.Limit})
		}
	}
	return out
}

// ErrGovernanceDenied reports a request a stage refused.
var ErrGovernanceDenied = errors.New("gateway: refused by governance")
