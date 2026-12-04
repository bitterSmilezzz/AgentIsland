//go:build !darwin && !linux

package skillspackage

import "os"

// Every entry point here reports the same sentinel: the platform has no
// handle-relative file layer, so nothing in this package can run. Individual
// messages would only hide that one fact behind several spellings.
func openDirectory(string) (*os.File, error)             { return nil, ErrUnsupportedPlatform }
func openChild(*os.File, string, bool) (*os.File, error) { return nil, ErrUnsupportedPlatform }

func writeNew(*os.File, string, []byte, bool) error         { return ErrUnsupportedPlatform }
func createDirExclusive(*os.File, string) (*os.File, error) { return nil, ErrUnsupportedPlatform }
func ensureChildDir(*os.File, string) error                 { return ErrUnsupportedPlatform }
func stageTree(*os.File, Tree) error                        { return ErrUnsupportedPlatform }
