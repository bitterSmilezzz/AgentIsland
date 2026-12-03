package layoutnative

import "agentisland.local/core/layout"

// Probe describes the windows and displays enumerated by a platform backend.
type Probe struct {
	Displays []layout.DisplayArea
	Windows  []layout.WindowCandidate
	Warnings []string
	Handles  map[string]layout.Handle
}
