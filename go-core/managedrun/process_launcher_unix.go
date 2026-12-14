//go:build unix

package managedrun

import "syscall"

func (p *ProcessLauncher) requestGracefulStop() error {
	p.mu.Lock()
	proc := p.cmd
	p.mu.Unlock()
	if proc == nil || proc.Process == nil {
		return ErrRunnerHandshakeTransport
	}
	return proc.Process.Signal(syscall.SIGTERM)
}
