package skillspackage

import (
	"errors"
	"runtime"
)

// ErrUnsupportedPlatform marks every refusal that exists because this platform
// lacks the primitive the operation needs, not because the input was bad.
//
// It is exported and wrapped (never replaced) so a caller — and above all a
// test — can decide "this platform does not support skill packages" with
// errors.Is instead of matching a message. That distinction matters on Windows,
// where the handle-relative file layer behind openat has no equivalent: the
// refusals are correct, and the tests must assert them rather than expect an
// install to succeed.
var ErrUnsupportedPlatform = errors.New("本平台技能包管理尚未接入")

func unsupportedPlatform() error { return ErrUnsupportedPlatform }

// Two limits exist and they are not the same limit.
//
//   - fileLayerAvailable: openat/mkdirat exist only on darwin and linux. On other
//     platforms nothing can be opened or written at all (files_other.go).
//   - installAvailable: install, edit and trash additionally require darwin. Linux
//     has the file layer, but those operations were never verified there, so they
//     report the same sentinel rather than pretend to work.
//
// Both answer errors.Is(err, ErrUnsupportedPlatform); keeping the two predicates
// apart means a Linux failure is not described as "Windows is missing a layer".
func fileLayerAvailable() bool { return runtime.GOOS == "darwin" || runtime.GOOS == "linux" }

func installAvailable() bool { return runtime.GOOS == "darwin" }

// refusal turns a failed directory open into the message the UI already shows,
// except when the failure is the platform itself: then the sentinel is returned
// unchanged, so a caller can tell "this directory is unreadable" apart from
// "this platform has no handle-relative file layer at all".
func refusal(err error, message string) error {
	if errors.Is(err, ErrUnsupportedPlatform) {
		return err
	}
	return errors.New(message)
}

// FileLayerAvailable reports whether the handle-relative file layer exists.
//
// Exported for the desktop layer, which must pick the same probe the core uses:
// a probe on an operation that only needs the file layer would let a platform
// without install support through, and its tests would then fail further down.
func FileLayerAvailable() bool { return fileLayerAvailable() }

// InstallAvailable reports whether install, edit and trash are verified here.
func InstallAvailable() bool { return installAvailable() }
