//go:build !windows

package plan

// platformReportsPosixModes says whether os.FileMode carries group/other bits.
// It is a build-tag constant rather than a probe of the predicate under test:
// asking fileModeIsPrivate which platform this is would make a broken predicate
// choose its own assertion branch and hide the regression.
const platformReportsPosixModes = true
