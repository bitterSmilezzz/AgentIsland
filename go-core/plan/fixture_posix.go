//go:build !windows

package plan

// fixtureBinaryName is the hook program name the tests create. POSIX has no
// suffix convention and the execute bit carries the meaning, so a bare name
// is both legal and the case worth testing (the real install path has no
// extension either).
const fixtureBinaryName = "agentisland"

// fixtureBinaryBytes is what the tests write as the program. Only the
// metadata matters to the store, never the content.
const fixtureBinaryBytes = "#!/bin/sh\n"

// fixtureExtension is the suffix a non-program file gets in the negative case.
// On POSIX any suffix is legal, so it is empty: the file is refused for its
// missing execute bit, not for its name.
const fixtureExtension = ""
