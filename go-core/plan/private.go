package plan

import "agentisland.local/core/prompts"

func promptsKnownPrivate(text string) bool {
	return prompts.KnownPrivate(text)
}
