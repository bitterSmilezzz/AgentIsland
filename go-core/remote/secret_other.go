//go:build !darwin || !cgo

package remote

import "errors"

type nativeSecrets struct{}

func (nativeSecrets) exists(string) bool         { return false }
func (nativeSecrets) read(string) (string, bool) { return "", false }
func (nativeSecrets) write(string, string) error {
	return errors.New("本平台未接系统钥匙串")
}
func (nativeSecrets) remove(string) bool { return false }
