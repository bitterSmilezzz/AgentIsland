//go:build !darwin

package skillspackage

import "os"

// Atomic publication needs a rename that a caller cannot observe half-done;
// this platform has none wired up, so it reports the same sentinel as the rest
// of the unsupported surface.
func publishDirectory(*os.File, string, *os.File, string, bool) error {
	return ErrUnsupportedPlatform
}
