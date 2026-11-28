//go:build !unix

package sessioncatalog

import (
	"errors"
	"os"
)

func openNoFollow(path string) (*os.File, error) {
	observed, err := os.Lstat(path)
	if err != nil || !observed.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	actual, err := file.Stat()
	if err != nil || !os.SameFile(observed, actual) {
		file.Close()
		return nil, errors.New("file identity changed")
	}
	return file, nil
}
