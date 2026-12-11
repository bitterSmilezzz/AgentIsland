//go:build !darwin || !cgo

package managedrun

func cgoEnabledForTest() bool { return false }
