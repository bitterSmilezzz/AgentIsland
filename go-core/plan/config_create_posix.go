//go:build !windows

package plan

import "os"

func createPrivateTemp(dir string) (*os.File, error) { return os.CreateTemp(dir, ".tmp-*") }

func mkdirPrivate(path string) error { return os.Mkdir(path, 0o700) }

func ensurePrivateRecordsDir(path string) error { return os.MkdirAll(path, 0o700) }

// mkdirOwned creates one directory with the same attributes the product uses for
// its own private directories. It exists for callers outside this package that
// must build a path the read predicates accept: on an elevated Windows token
// os.Mkdir inherits BUILTIN\\Administrators as the owner, and a directory on the
// way to a capture source is judged by that owner.
func mkdirOwned(path string) error { return os.Mkdir(path, 0o700) }
