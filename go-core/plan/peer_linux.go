//go:build linux

package plan

import (
	"net"
	"os"

	"golang.org/x/sys/unix"
)

// peerAllowed accepts only a connection from the current user. Linux reports the
// peer credential through SO_PEERCRED, the same fact the Darwin build reads from
// LOCAL_PEERCRED.
func peerAllowed(connection net.Conn) bool {
	unixConnection, ok := connection.(*net.UnixConn)
	if !ok {
		return false
	}
	raw, err := unixConnection.SyscallConn()
	if err != nil {
		return false
	}
	var cred *unix.Ucred
	var credErr error
	controlErr := raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	})
	if controlErr != nil || credErr != nil || cred == nil {
		return false
	}
	return cred.Uid == uint32(os.Geteuid())
}
