//go:build !darwin && !linux

package plan

import "net"

// peerAllowed refuses every connection on platforms where this build cannot
// read the peer credential. Windows has no Unix-socket peer identity, so the
// capture receiver stays unavailable there rather than accepting any local
// connection that happens to reach the socket.
func peerAllowed(connection net.Conn) bool { return false }
