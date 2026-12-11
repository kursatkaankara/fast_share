//go:build !windows

package core

import (
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
)

// reuseControl allows several programs (or several copies of FastShare) to
// listen for discovery broadcasts on the same UDP port.
func reuseControl(network, address string, c syscall.RawConn) error {
	var serr error
	err := c.Control(func(fd uintptr) {
		serr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEADDR, 1)
		if serr == nil && runtime.GOOS != "linux" && runtime.GOOS != "android" {
			// BSD/macOS need SO_REUSEPORT for several sockets on one port.
			serr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEPORT, 1)
		}
	})
	if err != nil {
		return err
	}
	return serr
}
