//go:build darwin || linux

package config

import (
	"os"
	"testing"
)

// TestMain lets one binary play both roles for the disk-full injection: the
// parent runs the tests, and a re-exec with diskfullHelperEnv set becomes the
// limited child. Without it the child would run the whole package's tests again
// under a write cap that breaks them at random points — including the very test
// asserting on the child.
func TestMain(m *testing.M) {
	if scenario := os.Getenv(diskfullHelperEnv); scenario != "" {
		os.Exit(runDiskfullChild(scenario))
	}
	os.Exit(m.Run())
}
