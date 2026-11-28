//go:build !darwin || !cgo

package projectauth

func anchorSupported() bool { return false }

type nativeAnchor struct{}

func (nativeAnchor) Read() ([]byte, error) { return nil, ErrAnchorUnavailable }
func (nativeAnchor) Write([]byte) error    { return ErrAnchorUnavailable }
