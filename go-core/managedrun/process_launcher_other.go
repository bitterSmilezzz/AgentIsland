//go:build !unix

package managedrun

func (p *ProcessLauncher) requestGracefulStop() error {
	return nil
}
