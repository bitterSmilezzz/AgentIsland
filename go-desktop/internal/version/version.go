// Package version carries the Go main line's version number.
//
// This constant is the code-side single source of truth. The root VERSION
// file must hold the same string: scripts/check-version.py rejects any drift
// between the two, the CHANGELOG's top entry and the README's version line.
//
// Source builds use this version. The macOS packager stamps the same value
// from VERSION through the Go linker and verifies it in the bundled executable.
package version

// Version is the current version of the Go main line.
const Version = "0.1.0"
