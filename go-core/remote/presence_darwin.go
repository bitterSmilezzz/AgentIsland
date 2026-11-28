//go:build darwin && cgo

package remote

/*
#cgo LDFLAGS: -framework CoreGraphics -framework ApplicationServices
#include <ApplicationServices/ApplicationServices.h>

static double agentisland_idle_seconds(int32_t event_type) {
	return CGEventSourceSecondsSinceLastEventType(kCGEventSourceStateCombinedSessionState, (CGEventType)event_type);
}

static int agentisland_display_asleep(void) {
	return CGDisplayIsAsleep(CGMainDisplayID());
}
*/
import "C"

import "math"

const (
	eventKeyDown        = 10
	eventLeftMouseDown  = 1
	eventRightMouseDown = 2
	eventMouseMoved     = 5
	eventScrollWheel    = 22
)

// PresenceSignals reads the same native probes as the Rust backend. Screen
// locking is not implemented there either, so it stays false.
func PresenceSignals() Presence {
	least := math.Inf(1)
	for _, eventType := range []int32{eventKeyDown, eventLeftMouseDown, eventRightMouseDown, eventMouseMoved, eventScrollWheel} {
		seconds := float64(C.agentisland_idle_seconds(C.int32_t(eventType)))
		if seconds < least {
			least = seconds
		}
	}
	var idle *float64
	if least >= 0 && least < 24*3600 {
		idle = &least
	}
	return Presence{DisplayAsleep: C.agentisland_display_asleep() == 1, IdleSeconds: idle}
}
