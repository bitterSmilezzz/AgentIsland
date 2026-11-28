//go:build !darwin

package projectauth

// CaptureRoot keeps authorization closed on platforms without native acceptance.
func CaptureRoot(string) (RootIdentity, error) {
	return RootIdentity{}, ErrRootUnsupported
}
