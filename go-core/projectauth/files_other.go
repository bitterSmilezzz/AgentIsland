//go:build !darwin

package projectauth

import "os"

func lockPolicy(string) (*os.File, error) { return nil, ErrAnchorUnavailable }
func readPolicy(string) ([]byte, error)   { return nil, ErrAnchorUnavailable }
func publishPolicy(string, []byte) error  { return ErrAnchorUnavailable }
