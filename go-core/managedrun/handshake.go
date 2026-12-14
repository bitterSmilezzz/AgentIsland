package managedrun

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"strings"
)

// Before this layer the launcher could only say "a process is running"; it could
// not say that the process was the one it started. The handshake answers that,
// with a one-time secret plus the process identity:
//
//	1. the launcher makes a 32-byte secret and hands it over standard input
//	   (not an environment variable: a child can pass those on, and other tools
//	   of the same user can read them);
//	2. the child echoes the secret back;
//	3. the launcher checks the echo AND the pid it recorded, and only both
//	   together yield a verified runner.
//
// Checking the secret alone is not enough: any process of the same user that
// learned the secret could stand in. The pid is pinned at launch, and because a
// pid is reused the ticket is single-use and must be redeemed at once.
//
// Ported from archive/rust-final-2026-11-29:app/src-tauri/src/managed_run_runner_handshake.rs.
// The pipe, the timeout and the stop sequence live in process_launcher.go once
// a real child is started; the handshake judgment itself stays here.

// SecretLen is the one-time secret's length: enough to resist guessing, short
// enough to travel down one pipe.
const SecretLen = 32

// MaxEchoBytes bounds what is read back. A normal echo is 64 hex characters.
const MaxEchoBytes = 4096

// Every refusal names one state that must fail closed, so a report can tell
// "the secret is wrong" from "the process is wrong".
var (
	ErrRunnerSecretMismatch     = errors.New("runner_secret_mismatch")
	ErrRunnerProcessMismatch    = errors.New("runner_process_mismatch")
	ErrRunnerInvalidIdentity    = errors.New("runner_invalid_identity")
	ErrRunnerHandshakeTimeout   = errors.New("runner_handshake_timeout")
	ErrRunnerHandshakeTransport = errors.New("runner_handshake_transport")
)

// HandshakeTicket is one launch's ticket. Redeeming consumes it, so one ticket
// cannot vouch for two processes.
type HandshakeTicket struct {
	RunnerID    string
	Generation  uint64
	ExpectedPID uint32
	secretHex   string
}

// IssueTicket makes a ticket and the secret to hand to the child. The identity
// is checked first: an empty id, a zero generation or a zero pid is not a
// launch, it is a mistake, and issuing a ticket would only hide it.
func IssueTicket(runnerID string, generation uint64, expectedPID uint32) (*HandshakeTicket, string, error) {
	if runnerID == "" || generation == 0 || expectedPID == 0 {
		return nil, "", ErrRunnerInvalidIdentity
	}
	secret := make([]byte, SecretLen)
	if _, err := rand.Read(secret); err != nil {
		return nil, "", ErrRunnerInvalidIdentity
	}
	hexSecret := hex.EncodeToString(secret)
	return &HandshakeTicket{RunnerID: runnerID, Generation: generation, ExpectedPID: expectedPID, secretHex: hexSecret}, hexSecret, nil
}

// Claim checks the echo and the observed pid. The order is deliberate: a wrong
// secret must not learn whether the pid was right.
func (t *HandshakeTicket) Claim(echoed string, observedPID uint32) error {
	provided := strings.TrimSpace(echoed)
	/* A different length already decides the answer; the comparison itself is
	 * constant-time so the check cannot leak a byte at a time. */
	if len(provided) != len(t.secretHex) || subtle.ConstantTimeCompare([]byte(provided), []byte(t.secretHex)) != 1 {
		return ErrRunnerSecretMismatch
	}
	if observedPID != t.ExpectedPID {
		return ErrRunnerProcessMismatch
	}
	return nil
}

// String makes the redaction automatic. A ticket that reaches a log through
// %v, %+v or %s prints without its secret — the point is that no caller has to
// remember to redact, because a secret that reaches a log is no longer a secret.
// GoString covers %#v, which bypasses String otherwise.
func (t HandshakeTicket) String() string { return "HandshakeTicket(<redacted secret>)" }

// GoString is %#v; without it a reference to the ticket would print the struct
// field by field, including the hex secret.
func (t HandshakeTicket) GoString() string { return "HandshakeTicket(<redacted secret>)" }
