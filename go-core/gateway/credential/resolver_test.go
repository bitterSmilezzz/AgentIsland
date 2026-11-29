package credential

import (
	"errors"
	"testing"
)

func TestResolveUsesOnlyTheConfiguredBackend(t *testing.T) {
	const fixture = "synthetic-gateway-value"
	for _, tc := range []struct {
		ref, backend, name string
	}{
		{"ENV:AI_TEST_REF", "env", "AI_TEST_REF"},
		{"KEYCHAIN:my-channel", "keychain", "my-channel"},
	} {
		t.Run(tc.ref, func(t *testing.T) {
			calls := 0
			check := func(backend, name string) {
				t.Helper()
				calls++
				if backend != tc.backend || name != tc.name {
					t.Fatalf("backend=%q name=%q, want %q/%q", backend, name, tc.backend, tc.name)
				}
			}
			value, err := resolve(tc.ref, func(name string) (string, bool) {
				check("env", name)
				return fixture, true
			}, func(name string) (string, error) {
				check("keychain", name)
				return fixture, nil
			})
			if err != nil || value != fixture || calls != 1 {
				t.Fatalf("credential resolve: match=%t calls=%d err=%v", value == fixture, calls, err)
			}
		})
	}
}

func TestResolveFailsClosed(t *testing.T) {
	failure := errors.New("backend unavailable")
	for _, ref := range []string{"", "ENV:", "KEYCHAIN:", "KEYCHAIN:bad\x00name", "FILE:other", "KEYCHAIN:missing"} {
		t.Run(ref, func(t *testing.T) {
			value, err := resolve(ref, func(string) (string, bool) {
				t.Fatal("unexpected environment fallback")
				return "", false
			}, func(name string) (string, error) {
				if ref != "KEYCHAIN:missing" || name != "missing" {
					t.Fatal("malformed reference reached Keychain")
				}
				return "", failure
			})
			if err == nil || value != "" {
				t.Fatal("credential must be unavailable")
			}
		})
	}
}

func TestResolveRejectsMissingOrInvalidEnvCredentials(t *testing.T) {
	for _, value := range []string{"", "  ", "two\nlines"} {
		result, err := resolve("ENV:AI_TEST_REF", func(string) (string, bool) { return value, value != "" }, nil)
		if err == nil || result != "" {
			t.Fatal("missing or malformed credential returned to caller")
		}
	}
}
