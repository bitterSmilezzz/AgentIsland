//go:build darwin && cgo

package managedrun

// cgoEnabledForTest reports whether this build has the native keychain backend.
// It exists so a test can skip rather than assume: a pure-Go build of this
// package has the refusing backend even on darwin.
func cgoEnabledForTest() bool { return true }
