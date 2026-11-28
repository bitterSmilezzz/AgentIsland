// Package version carries the Go main line's version number.
//
// This constant is the code-side single source of truth. The root VERSION
// file must hold the same string: scripts/check-version.py rejects any drift
// between the two, the CHANGELOG's top entry and the README's version line.
//
// The release build stamps main.version through -ldflags, so an unstamped
// "go run" still reports the real version instead of a placeholder.
package version

// Version is the current version of the Go main line.
const Version = "0.1.0"
