//go:build windows

package plan

// fixtureBinaryName must carry a launchable suffix on Windows: the platform
// has no execute bit, so the store recognises a program by its extension
// (filemode_windows.go). A bare `agentisland` would be refused.
const fixtureBinaryName = "agentisland.exe"

// fixtureBinaryBytes is never executed by these tests; the store only stats
// the path. Empty bytes avoid claiming to be a shell script this platform
// cannot run.
const fixtureBinaryBytes = ""

// fixtureExtension is the suffix the negative case uses. On Windows the name
// is what makes a file unlaunchable, so the negative case needs a real,
// non-executable suffix.
const fixtureExtension = ".txt"
