package server

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Cooldown policy. A window is the shortest interval the operator can count on
// before a failing member is tried again; the thresholds are deliberately small
// enough that one bad answer does not park a healthy upstream.
const (
	// defaultCooldown is used when the upstream states no Retry-After.
	defaultCooldown = 5 * time.Second
	// maxCooldown bounds a peer's Retry-After so one header cannot park a
	// member for an hour.
	maxCooldown = 10 * time.Minute
	// failureThreshold is the number of consecutive attributable failures that
	// takes a member out for one window. One failure does not: a single 502 on
	// a healthy upstream is common.
	failureThreshold = 3
)

// attemptError is one failed attempt that the client has not seen. "retryable"
// says another member may still answer this request; "dial" says the attempt
// never got a reply at all, which is what the consecutive-failure counter
// counts (a 400 is not the member's fault).
type attemptError struct {
	code       string
	status     int
	retryable  bool
	dial       bool
	retryAfter time.Duration
}

// retryAfter reads the peer's stated wait. A malformed or missing header keeps
// the policy window: the header is a hint, not a number to trust blindly.
func retryAfter(resp *http.Response) time.Duration {
	raw := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if raw == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(raw); err == nil {
		if seconds <= 0 {
			return 0
		}
		return capWindow(time.Duration(seconds) * time.Second)
	}
	if when, err := http.ParseTime(raw); err == nil {
		if wait := time.Until(when); wait > 0 {
			return capWindow(wait)
		}
	}
	return 0
}

func capWindow(window time.Duration) time.Duration {
	if window > maxCooldown {
		return maxCooldown
	}
	return window
}

// cool applies the cooldown this failure earns. A throttling failure always
// cools for the stated window (rate limiting is the peer asking for room);
// other retryable failures cool only after the failure threshold, so one flaky
// answer does not remove a member.
func (e *attemptError) cool(s *Server, model string, index int) {
	if e == nil {
		return
	}
	if e.status == http.StatusTooManyRequests {
		window := e.retryAfter
		if window <= 0 {
			window = s.cooldownWindow
		}
		s.selection.cooldown(model, index, capWindow(window))
		return
	}
	// A non-dial failure has already been counted by observe once the attempt's
	// record was written, so the threshold is read there, not counted twice.
	if s.selection.failed(model, index, failureThreshold) {
		s.selection.cooldown(model, index, s.window())
	}
}

// retryableStatus reports whether another member could answer differently.
// Throttling and server-side failures might; a request-shaped status (400,
// 404, 422) is the same answer everywhere, so it reaches the client unchanged.
func retryableStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable,
		http.StatusGatewayTimeout, http.StatusInternalServerError:
		return true
	}
	return false
}

// retryableClass reports whether a class the gateway recorded could plausibly
// change on another member. Request-shaped failures cannot: resending the same
// bytes fails the same way everywhere.
func retryableClass(errClass string) bool {
	switch errClass {
	case "upstream_connection", "unexpected_stream_content_type", "stream_close", "http_429":
		return true
	}
	return strings.HasPrefix(errClass, "http_5")
}

// responseStarted is a conservative answer: a recorder that already wrote a
// header has committed this response, so no other member may speak.
func responseStarted(w http.ResponseWriter) bool {
	type written interface{ Written() bool }
	if probe, ok := w.(written); ok {
		return probe.Written()
	}
	return false
}

// cooldownWindow supplies the per-server policy window, defaulting so a Server
// built in a test still cools.
func (s *Server) window() time.Duration {
	if s.cooldownWindow > 0 {
		return s.cooldownWindow
	}
	return defaultCooldown
}
