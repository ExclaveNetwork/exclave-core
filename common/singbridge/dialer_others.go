//go:build !aix && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris && !windows

package singbridge

import (
	"net"
	"syscall"
)

const canConnect = false

func connect(_ syscall.RawConn, _ *net.UDPAddr) error {
	panic("unsupported")
}
