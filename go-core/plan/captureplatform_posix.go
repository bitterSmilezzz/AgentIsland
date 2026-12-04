//go:build !windows

package plan

// platformCanCapturePlan is false where the hook command cannot be shown to run.
// On POSIX the execute bit plus single-quoting is the established form.
const platformCanCapturePlan = true
