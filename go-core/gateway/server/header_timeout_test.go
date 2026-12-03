package server

import (
	"bufio"
	"fmt"
	"net"
	"testing"
	"time"
)

// TestHeaderTimeoutClosesASilentConnection pins the first-byte timeout stub
// case: a client that connects and then says nothing must be dropped.
//
// ReadHeaderTimeout is the only thing stopping a half-open connection from
// holding a handler goroutine forever — with no timeout, a single peer that
// opens sockets and stalls can exhaust the listener. The constant is wired in
// Serve(); nothing else asserts that the wiring still exists, so removing the
// field would leave every handler test green.
//
// The wait is bounded on purpose: the test must fail rather than hang if the
// timeout is dropped.
func TestHeaderTimeoutClosesASilentConnection(t *testing.T) {
	cfg := testConfig("http://127.0.0.1:1/v1")
	cfg.Listen.Host = "127.0.0.1"
	cfg.Listen.Port = 18373
	srv := newTestServer(t, cfg)

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve() }()
	waitListening(t, cfg.Listen.Host, cfg.Listen.Port, 2*time.Second)
	t.Cleanup(func() { _ = srv.Shutdown() })

	conn, err := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", cfg.Listen.Host, cfg.Listen.Port), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// Connect and stay silent: no request line, no headers.
	_ = conn.SetReadDeadline(time.Now().Add(ConnTimeout + 4*time.Second))
	reader := bufio.NewReader(conn)
	_, readErr := reader.ReadString('\n')
	if readErr == nil {
		t.Fatal("a silent connection was answered; the header timeout is not in force")
	}
	// The server may close the connection (EOF) or reply 408 before closing;
	// either way the read must end well before the deadline, not hang.
	if netErr, ok := readErr.(net.Error); ok && netErr.Timeout() {
		t.Fatalf("the client-side deadline fired: the server never closed a silent connection (ConnTimeout=%s)", ConnTimeout)
	}
}
