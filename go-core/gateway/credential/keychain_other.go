//go:build !darwin || !cgo

package credential

import "errors"

func readKeychain(string) (string, error) {
	return "", errors.New("macOS Keychain is unavailable in this build")
}
