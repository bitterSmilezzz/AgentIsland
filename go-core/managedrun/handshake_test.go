package managedrun

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestIssueRefusesAnImpossibleIdentity(t *testing.T) {
	for _, c := range []struct {
		id  string
		gen uint64
		pid uint32
	}{{"", 1, 7}, {"runner", 0, 7}, {"runner", 1, 0}} {
		if _, _, err := IssueTicket(c.id, c.gen, c.pid); !errors.Is(err, ErrRunnerInvalidIdentity) {
			t.Fatalf("%+v was issued a ticket", c)
		}
	}
}

func TestIssueHandsOutADistinctSecretEachTime(t *testing.T) {
	first, firstSecret, err := IssueTicket("runner", 1, 7)
	if err != nil {
		t.Fatal(err)
	}
	second, secondSecret, err := IssueTicket("runner", 1, 7)
	if err != nil {
		t.Fatal(err)
	}
	/* Both launches got a ticket and a secret; they must not be the same one. */
	if len(firstSecret) == 0 || len(secondSecret) == 0 {
		t.Fatalf("empty secret: %d %d", len(firstSecret), len(secondSecret))
	}
	if firstSecret == secondSecret {
		t.Fatalf("two launches got the same secret (len %d)", len(firstSecret))
	}
	if len(firstSecret) != SecretLen*2 {
		t.Fatalf("the handed-out secret must be hex of %d bytes: %d chars", SecretLen, len(firstSecret))
	}
	/* The ticket must accept its own secret, not the other launch's. */
	if err := first.Claim(firstSecret, 7); err != nil {
		t.Fatalf("its own secret: %v", err)
	}
	if err := second.Claim(firstSecret, 7); !errors.Is(err, ErrRunnerSecretMismatch) {
		t.Fatalf("a foreign secret: got %v, want a secret mismatch", err)
	}
}

func TestAWrongSecretIsRefusedBeforeTheProcessIsMentioned(t *testing.T) {
	/* The order matters: a wrong secret must not learn whether the pid was right. */
	ticket, secret, err := IssueTicket("runner", 1, 7)
	if err != nil {
		t.Fatal(err)
	}
	if err := ticket.Claim("wrong", 7); !errors.Is(err, ErrRunnerSecretMismatch) {
		t.Fatalf("got %v, want a secret mismatch", err)
	}
	/* Even with a wrong pid, the answer stays the same refusal. */
	if err := ticket.Claim("wrong", 99); !errors.Is(err, ErrRunnerSecretMismatch) {
		t.Fatalf("got %v, want a secret mismatch, never a process one", err)
	}
	if err := ticket.Claim(secret, 7); err != nil {
		t.Fatalf("the real secret: %v", err)
	}
}

func TestTheRightSecretWithAnotherProcessIsStillRefused(t *testing.T) {
	/* Anyone of the same user who learned the secret could otherwise stand in,
	 * which is exactly why the pid is pinned as well. */
	ticket, secret, err := IssueTicket("runner", 1, 7)
	if err != nil {
		t.Fatal(err)
	}
	if err := ticket.Claim(secret, 8); !errors.Is(err, ErrRunnerProcessMismatch) {
		t.Fatalf("got %v, want a process mismatch", err)
	}
}

func TestEchoWhitespaceIsTrimmedButNothingElseIsForgiven(t *testing.T) {
	ticket, secret, err := IssueTicket("runner", 1, 7)
	if err != nil {
		t.Fatal(err)
	}
	if err := ticket.Claim("  "+secret+"\r\n", 7); err != nil {
		t.Fatalf("surrounding whitespace must not fail the handshake: %v", err)
	}
	caseChanged := strings.ToUpper(secret)
	if caseChanged != secret && errors.Is(ticket.Claim(caseChanged, 7), nil) {
		t.Fatal("a different hex case must not be accepted as the same secret")
	}
}

func TestATicketNeverPrintsItsSecret(t *testing.T) {
	ticket, secret, err := IssueTicket("runner", 1, 7)
	if err != nil {
		t.Fatal(err)
	}
	/* Every formatting verb a log line might use must redact: %v and %+v go
	 * through String, %#v through GoString. Testing the formatter rather than a
	 * helper is the point — no caller has to remember to redact. */
	for _, verb := range []string{"%v", "%+v", "%s", "%#v"} {
		formatted := fmt.Sprintf(verb, ticket)
		if !strings.Contains(formatted, "redacted") {
			t.Fatalf("%s printed %q without a redaction marker", verb, formatted)
		}
		if strings.Contains(formatted, secret) || strings.Contains(formatted, secret[:8]) {
			t.Fatalf("%s leaked the secret: %q", verb, formatted)
		}
	}
	/* The value form still has to work: a diagnostic that cannot print the id is
	 * useless. */
	if formatted := fmt.Sprintf("%v", ticket); !strings.Contains(formatted, "HandshakeTicket") {
		t.Fatalf("the redacted form must still name the type: %q", formatted)
	}
}
