package prompts_test

import (
	"strings"
	"testing"

	"agentisland.local/core/prompts"
	"agentisland.local/core/redact"
)

// Two credential inventories exist in this build: prompts.KnownPrivate decides
// what may be written to disk, shown as a preview or copied into a skill, and
// redact decides what is masked in transit. They are allowed to differ in how
// they parse (redact works on regex spans, KnownPrivate on prefixes and
// key=value lines), but not in which credential families they know.
//
// They did differ: a Google AIza key and a GitLab glpat- token were masked by
// the gateway and written verbatim into tasks.v1.json, because only redact
// listed them. That is not a policy choice -- nobody decided "store Google
// keys in the clear" -- it is two lists drifting because nothing compared
// them.
//
// This test derives its fixture from redact's own matcher: whatever redact
// masks must also be recognised here. Adding a family to one list without the
// other fails this case, which is the whole point.
func TestEveryShapeTheRedactorMasksIsAlsoKnownPrivate(t *testing.T) {
	// Kinds of secret material redact is configured to mask. Only KindSecret
	// belongs to this comparison: ID card numbers, phone numbers and e-mail
	// addresses are personal data, not credentials, and KnownPrivate makes no
	// promise about them.
	samples := []string{
		"sk-" + strings.Repeat("a", 24),
		"pk-" + strings.Repeat("b", 24),
		"rk-" + strings.Repeat("c", 24),
		"ghp_" + strings.Repeat("d", 24),
		"github_pat_" + strings.Repeat("e", 24),
		"glpat-" + strings.Repeat("f", 24),
		"xoxb-" + strings.Repeat("g", 24),
		"AKIA" + strings.Repeat("H", 16),
		"AIza" + strings.Repeat("I", 30),
	}
	r := redact.New(redact.Config{})
	for _, sample := range samples {
		result := r.Redact(sample)
		masked := result.Text != sample || len(result.Spans) > 0
		if !masked {
			t.Fatalf("fixture is wrong: redact does not mask %q, so it proves nothing about KnownPrivate", sample)
		}
		if !prompts.KnownPrivate(sample) {
			t.Fatalf("redact masks %q in transit but KnownPrivate does not recognise it: the same text would be written to disk in the clear", sample)
		}
	}
}
