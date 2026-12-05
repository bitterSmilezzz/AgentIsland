//go:build !windows

package plan

import "os"

func createPrivateTemp(dir string) (*os.File, error) { return os.CreateTemp(dir, ".tmp-*") }

func mkdirPrivate(path string) error { return os.Mkdir(path, 0o700) }

func ensurePrivateRecordsDir(path string) error { return os.MkdirAll(path, 0o700) }
