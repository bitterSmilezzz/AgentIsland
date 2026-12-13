package update

import "testing"

// The skip setting is a version, not a flag: "do not offer me 0.0.380".
// TestPromptAndSkipDecisions covers the ordinary cases. What it does not cover
// is the setting going stale -- the user skips 0.0.380 while running 0.0.379,
// upgrades past it to 0.0.381, and then something offers 0.0.380 again.
//
// Both questions must answer no, and for the right reason: it is not offered
// because it is not newer, and it is not "the skipped version" because skip
// only ever meant "not until I am past this".
func TestAStaleSkipNeitherPromptsNorCountsAsSkipped(t *testing.T) {
	skipped := "0.0.380"
	if ShouldPromptUpdate("0.0.380", "0.0.381", &skipped) {
		t.Fatal("a version the user already has must not be offered")
	}
	if IsSkippedVersion("0.0.380", "0.0.381", &skipped) {
		t.Fatal("a version at or below the running build is not skipped; it is simply not newer")
	}

	// And the setting must not silence the next real update either: skip is a
	// version, so once the build is past it the setting has done its job.
	if !ShouldPromptUpdate("0.0.382", "0.0.381", &skipped) {
		t.Fatal("a skipped version that is already behind must not silence the next one")
	}
	// "Skipped" names one version, not a threshold. A target NEWER than the
	// skipped one is a different update and must be offered; an implementation
	// that compared with "not less than" would swallow every later version.
	if IsSkippedVersion("0.0.382", "0.0.379", &skipped) {
		t.Fatal("a version newer than the skipped one is a different update, not the skipped one")
	}
	if !ShouldPromptUpdate("0.0.382", "0.0.379", &skipped) {
		t.Fatal("skipping 0.0.380 must not silence 0.0.382")
	}
}
