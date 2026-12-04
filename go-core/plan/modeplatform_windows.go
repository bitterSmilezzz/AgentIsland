//go:build windows

package plan

// platformReportsPosixModes is false here: os.FileMode on Windows carries only
// the read-only attribute, never group/other permission bits.
const platformReportsPosixModes = false
