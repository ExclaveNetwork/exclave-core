package singbridge

import (
	"errors"
	"net"
	"syscall"

	"golang.org/x/sys/windows"
)

const canConnect = true

func connect(rawConn syscall.RawConn, addr *net.UDPAddr) error {
	var sockaddr windows.Sockaddr
	if addr.AddrPort().Addr().Is4() || addr.AddrPort().Addr().Is4In6() {
		sockaddr = &windows.SockaddrInet4{
			Port: addr.Port,
			Addr: addr.AddrPort().Addr().As4(),
		}
	} else {
		sockaddr = &windows.SockaddrInet6{
			Port: addr.Port,
			Addr: addr.AddrPort().Addr().As16(),
		}
	}
	var innerErr error
	outerErr := rawConn.Control(func(fd uintptr) {
		if _, e := windows.Getpeername(windows.Handle(fd)); errors.Is(e, windows.WSAENOTCONN) {
			innerErr = windows.Connect(windows.Handle(fd), sockaddr)
		}
	})
	if outerErr != nil {
		return outerErr
	}
	if innerErr != nil {
		return innerErr
	}
	return nil
}
