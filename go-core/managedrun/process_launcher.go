package managedrun

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	DefaultHandshakeTimeout = 10 * time.Second
	DefaultStopGrace        = 5 * time.Second
	killReapLimit           = 5 * time.Second
	pollInterval            = 20 * time.Millisecond
)

type StopOutcome struct {
	Forced bool
	Code   *int
}

type ProcessLauncher struct {
	RunnerID   string
	Generation uint64
	Path       string
	Args       []string

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	reader *bufio.Reader

	mu      sync.Mutex
	started bool
	exited  bool
	exitErr error
	exit    *int
}

func NewProcessLauncher(runnerID string, generation uint64, path string, args ...string) (*ProcessLauncher, error) {
	if runnerID == "" || generation == 0 || strings.TrimSpace(path) == "" {
		return nil, ErrRunnerInvalidIdentity
	}
	return &ProcessLauncher{RunnerID: runnerID, Generation: generation, Path: path, Args: append([]string(nil), args...)}, nil
}

func (p *ProcessLauncher) Start() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.started {
		return fmt.Errorf("managedrun: process already started")
	}
	cmd := exec.Command(p.Path, p.Args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return err
	}
	p.cmd = cmd
	p.stdin = stdin
	p.stdout = stdout
	p.started = true
	go p.waitBackground()
	return nil
}

func (p *ProcessLauncher) waitBackground() {
	err := p.cmd.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.exited = true
	p.exitErr = err
	if err == nil {
		zero := 0
		p.exit = &zero
		return
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code := exitErr.ExitCode()
		p.exit = &code
	}
}

func (p *ProcessLauncher) Ticket() (*HandshakeTicket, string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.started || p.cmd == nil || p.cmd.Process == nil {
		return nil, "", ErrRunnerHandshakeTransport
	}
	pid := uint32(p.cmd.Process.Pid)
	if pid == 0 {
		return nil, "", ErrRunnerInvalidIdentity
	}
	return IssueTicket(p.RunnerID, p.Generation, pid)
}

func (p *ProcessLauncher) DeliverSecret(secret string) error {
	p.mu.Lock()
	stdin := p.stdin
	p.mu.Unlock()
	if stdin == nil {
		return ErrRunnerHandshakeTransport
	}
	if _, err := io.WriteString(stdin, secret+"\n"); err != nil {
		return ErrRunnerHandshakeTransport
	}
	if err := stdin.Close(); err != nil {
		return ErrRunnerHandshakeTransport
	}
	p.mu.Lock()
	p.stdin = nil
	p.mu.Unlock()
	return nil
}

func (p *ProcessLauncher) ReadEcho(timeout time.Duration) (string, error) { return p.readLine(timeout) }
func (p *ProcessLauncher) ReadLine(timeout time.Duration) (string, error) { return p.readLine(timeout) }

func (p *ProcessLauncher) readLine(timeout time.Duration) (string, error) {
	p.mu.Lock()
	if p.reader == nil {
		if p.stdout == nil {
			p.mu.Unlock()
			return "", ErrRunnerHandshakeTransport
		}
		p.reader = bufio.NewReader(p.stdout)
	}
	reader := p.reader
	p.mu.Unlock()
	if timeout <= 0 {
		timeout = DefaultHandshakeTimeout
	}
	type lineResult struct {
		line string
		err  error
	}
	ch := make(chan lineResult, 1)
	go func() {
		limited := bufio.NewReader(&io.LimitedReader{R: reader, N: MaxEchoBytes})
		line, err := limited.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			ch <- lineResult{"", ErrRunnerHandshakeTransport}
			return
		}
		if len(line) > MaxEchoBytes {
			ch <- lineResult{"", ErrRunnerHandshakeTransport}
			return
		}
		ch <- lineResult{strings.TrimSpace(line), nil}
	}()
	select {
	case res := <-ch:
		return res.line, res.err
	case <-time.After(timeout):
		_ = p.Stop()
		return "", ErrRunnerHandshakeTimeout
	}
}

func (p *ProcessLauncher) PID() uint32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return uint32(p.cmd.Process.Pid)
}

func (p *ProcessLauncher) TryWait() (*int, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.started {
		return nil, false, ErrRunnerHandshakeTransport
	}
	if !p.exited {
		return nil, false, nil
	}
	if p.exit == nil && p.exitErr != nil {
		return nil, true, p.exitErr
	}
	return p.exit, true, nil
}

func (p *ProcessLauncher) Stop() error { return p.stopNow(true) }

func (p *ProcessLauncher) StopGracefully(grace time.Duration) (StopOutcome, error) {
	if grace <= 0 {
		grace = DefaultStopGrace
	}
	_ = p.requestGracefulStop()
	started := time.Now()
	for time.Since(started) < grace {
		code, done, err := p.TryWait()
		if err != nil && !p.exited {
			return StopOutcome{}, err
		}
		if done {
			return StopOutcome{Forced: false, Code: code}, nil
		}
		time.Sleep(pollInterval)
	}
	if err := p.stopNow(true); err != nil {
		return StopOutcome{}, err
	}
	code, _, _ := p.TryWait()
	return StopOutcome{Forced: true, Code: code}, nil
}

func (p *ProcessLauncher) stopNow(kill bool) error {
	p.mu.Lock()
	cmd := p.cmd
	already := p.exited
	p.mu.Unlock()
	if cmd == nil || cmd.Process == nil || already {
		return nil
	}
	if kill {
		_ = cmd.Process.Kill()
	}
	deadline := time.Now().Add(killReapLimit)
	for time.Now().Before(deadline) {
		_, done, _ := p.TryWait()
		if done {
			return nil
		}
		time.Sleep(pollInterval)
	}
	return fmt.Errorf("managedrun: child pid %d did not exit after kill", cmd.Process.Pid)
}
