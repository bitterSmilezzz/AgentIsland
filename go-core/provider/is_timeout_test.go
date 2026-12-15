package provider

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

type timeoutNetError struct{ timeout bool }

func (e timeoutNetError) Error() string   { return "dial tcp: i/o timeout" }
func (e timeoutNetError) Timeout() bool   { return e.timeout }
func (e timeoutNetError) Temporary() bool { return e.timeout }

// isTimeout decides whether a read failure is reported as the timeout code
// ("服务读取超时") or the generic unavailable code. The classification is what
// the settings page shows when a manual model read fails, so the two sides
// must not collapse into one another: a deadline must read as a timeout, and a
// refusal or a plain error must not.
func TestIsTimeoutSeparatesDeadlinesFromOtherFailures(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"net timeout", timeoutNetError{true}, true},
		{"net non-timeout", timeoutNetError{false}, false},
		{"context deadline", context.DeadlineExceeded, true},
		{"context cancelled", context.Canceled, false},
		{"plain error", errors.New("connection refused"), false},
		{"wrapped timeout", fmt.Errorf("read: %w", timeoutNetError{true}), true},
		{"nil", nil, false},
	}
	for _, tc := range cases {
		if got := isTimeout(tc.err); got != tc.want {
			t.Errorf("%s: isTimeout = %v, want %v", tc.name, got, tc.want)
		}
	}
}
