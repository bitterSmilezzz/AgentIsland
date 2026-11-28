package plan

import (
	"net"
	"os"

	"golang.org/x/sys/unix"
)

// peerAllowed accepts only a connection from the current user.
func peerAllowed(connection net.Conn) bool {
	unixConnection, ok := connection.(*net.UnixConn)
	if !ok {
		return false
	}
	raw, err := unixConnection.SyscallConn()
	if err != nil {
		return false
	}
	allowed := false
	var cred *unix.Xucred
	controlErr := raw.Control(func(fd uintptr) {
		cred, err = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	})
	if controlErr != nil || err != nil || cred == nil {
		return false
	}
	allowed = cred.Uid == uint32(os.Geteuid())
	return allowed
}
