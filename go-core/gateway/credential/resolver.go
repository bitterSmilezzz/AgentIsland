// Package credential resolves the gateway's upstream credential references.
package credential

import (
	"errors"
	"os"
	"strings"
	"unicode/utf8"
)

const keychainService = "com.agentisland.gateway.v1"

// Resolve borrows the value for one request. It never caches credentials or
// queries a second backend when the configured one is unavailable.
func Resolve(ref string) (string, error) {
	return resolve(ref, os.LookupEnv, readKeychain)
}

func resolve(ref string, env func(string) (string, bool), keychain func(string) (string, error)) (string, error) {
	kind, name, valid := strings.Cut(ref, ":")
	if !valid || strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\x00\r\n") || !utf8.ValidString(name) {
		return "", errors.New("invalid credential reference")
	}
	var value string
	switch kind {
	case "ENV":
		value, _ = env(name)
	case "KEYCHAIN":
		var err error
		value, err = keychain(name)
		if err != nil {
			return "", err
		}
	default:
		return "", errors.New("unsupported credential reference")
	}
	if strings.TrimSpace(value) == "" || strings.ContainsAny(value, "\x00\r\n") {
		return "", errors.New("upstream credential is unavailable or invalid")
	}
	return value, nil
}
