package plan

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	// MaxFrame bounds one hook frame.
	MaxFrame = 512 * 1024
	// Exchange bounds one client exchange.
	Exchange = 750 * time.Millisecond
	// SourceReady bounds how long a missing transcript may be retried.
	SourceReady = 200 * time.Millisecond
)

// DefaultReceiverRoot is the private directory shared by the app and the hook
// command for the current user.
func DefaultReceiverRoot() string {
	return filepath.Join("/private/tmp", fmt.Sprintf("agentisland-plans-%d", os.Geteuid()))
}

// Receiver accepts the local hook payloads on a private Unix socket. It is
// started only by the explicit capture lifecycle.
type Receiver struct {
	listener net.Listener
	store    *Store
	guard    func() error
	path     string
	done     chan struct{}
	stopOnce sync.Once
	mu       sync.Mutex
	received uint64
	rejected uint64
	lastMS   int64
}

// StartReceiver opens the socket under dir. The directory must be private to
// the current user and must not be a symlink.
func StartReceiver(dir string, store *Store, guard func() error) (*Receiver, error) {
	if !absolutePlain(dir) {
		return nil, ErrorSource
	}
	info, err := os.Lstat(dir)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, ErrorSource
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, ErrorSource
	}
	path := filepath.Join(dir, "receiver.sock")
	if existing, err := os.Lstat(path); err == nil {
		if existing.Mode()&os.ModeSocket == 0 {
			return nil, ErrorSource
		}
		if err := os.Remove(path); err != nil {
			return nil, ErrorSource
		}
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, ErrorSource
	}
	if err := os.Chmod(path, 0o600); err != nil {
		listener.Close()
		os.Remove(path)
		return nil, ErrorSource
	}
	receiver := &Receiver{listener: listener, store: store, guard: guard, path: path, done: make(chan struct{})}
	go receiver.serve()
	return receiver, nil
}

// Stop closes the listener and removes the socket. It reports only after the
// accept loop has finished.
func (r *Receiver) Stop() error {
	var result error
	r.stopOnce.Do(func() {
		close(r.done)
		result = r.listener.Close()
		os.Remove(r.path)
		if errors.Is(result, net.ErrClosed) {
			result = nil
		}
	})
	return result
}

func (r *Receiver) serve() {
	for {
		connection, err := r.listener.Accept()
		if err != nil {
			select {
			case <-r.done:
				return
			default:
				continue
			}
		}
		go r.handle(connection)
	}
}

func (r *Receiver) handle(connection net.Conn) {
	defer connection.Close()
	deadline := time.Now().Add(Exchange)
	_ = connection.SetDeadline(deadline)
	if !peerAllowed(connection) {
		return
	}
	body, err := readFrame(connection)
	if err != nil || len(body) == 0 || len(body) > MaxFrame {
		r.record(false)
		writeAck(connection, false)
		return
	}
	ready := time.Now().Add(SourceReady)
	for {
		if r.guard != nil {
			if err := r.guard(); err != nil {
				r.record(false)
				writeAck(connection, false)
				return
			}
		}
		accepted, ingestErr := r.store.transaction(func(candidate *Store) (bool, error) {
			_, err := candidate.Ingest(body, time.Now())
			if err == ErrorSourceMissing {
				return false, ErrorSourceMissing
			}
			return err == nil, nil
		})
		if ingestErr == ErrorSourceMissing && time.Now().Before(ready) {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		r.record(accepted)
		writeAck(connection, accepted)
		return
	}
}

// Stats returns the counters for the UI status view.
func (r *Receiver) Stats() (uint64, uint64, *int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var last *int64
	if r.lastMS > 0 {
		value := r.lastMS
		last = &value
	}
	return r.received, r.rejected, last
}

func (r *Receiver) record(accepted bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if accepted {
		r.received++
		r.lastMS = time.Now().UnixMilli()
		return
	}
	r.rejected++
}

func readFrame(connection net.Conn) ([]byte, error) {
	header := make([]byte, 4)
	if _, err := io.ReadFull(connection, header); err != nil {
		return nil, err
	}
	size := int(binary.BigEndian.Uint32(header))
	if size == 0 || size > MaxFrame {
		return nil, ErrorInput
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(connection, body); err != nil {
		return nil, err
	}
	extra := make([]byte, 1)
	if n, err := connection.Read(extra); n != 0 || (err != nil && err != io.EOF) {
		return nil, ErrorInput
	}
	return body, nil
}

func writeAck(connection net.Conn, accepted bool) {
	value := byte(1)
	if accepted {
		value = 0
	}
	_ = connection.SetWriteDeadline(time.Now().Add(Exchange))
	_, _ = connection.Write([]byte{value})
}

// SendFrame delivers one hook payload to an already running receiver. It is
// used by the --claude-plan-hook command.
func SendFrame(socketPath string, body []byte, timeout time.Duration) error {
	if len(body) == 0 || len(body) > MaxFrame {
		return ErrorInput
	}
	connection, err := net.DialTimeout("unix", socketPath, timeout)
	if err != nil {
		return ErrorUnavailable
	}
	defer connection.Close()
	deadline := time.Now().Add(timeout)
	_ = connection.SetDeadline(deadline)
	if !peerAllowed(connection) {
		return ErrorUnavailable
	}
	frame := make([]byte, 4)
	binary.BigEndian.PutUint32(frame, uint32(len(body)))
	if _, err := connection.Write(frame); err != nil {
		return ErrorUnavailable
	}
	if _, err := connection.Write(body); err != nil {
		return ErrorUnavailable
	}
	if unixConnection, ok := connection.(*net.UnixConn); ok {
		if err := unixConnection.CloseWrite(); err != nil {
			return ErrorUnavailable
		}
	}
	ack := make([]byte, 1)
	if _, err := io.ReadFull(connection, ack); err != nil {
		return ErrorUnavailable
	}
	if ack[0] != 0 {
		return ErrorRejected
	}
	return nil
}
