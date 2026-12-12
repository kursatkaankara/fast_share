//go:build darwin && cgo

package ble

import "C"

import (
	"net"
	"os"
	"unsafe"

	"github.com/kursatkaankara/fast_share/core"
)

// Callbacks from the Objective-C side (ble_darwin.go). They run on the
// CoreBluetooth queue.

var stateNames = [...]string{core.BTStarting, core.BTOn, core.BTOff, core.BTUnauthorized, core.BTUnsupported}

//export fsbleState
func fsbleState(s C.int) {
	h := currentHost()
	if h == nil || s < 0 || int(s) >= len(stateNames) {
		return
	}
	h.BluetoothState(stateNames[s])
}

//export fsblePeer
func fsblePeer(p unsafe.Pointer, n C.int) C.int {
	h := currentHost()
	if h == nil || n <= 0 || n > 4096 {
		return 0
	}
	if h.BluetoothPeer(C.GoBytes(p, n)) {
		return 1
	}
	return 0
}

//export fsbleConn
func fsbleConn(fd C.int, initiator C.int, name *C.char) {
	f := os.NewFile(uintptr(fd), "l2cap")
	h := currentHost()
	if h == nil {
		f.Close()
		return
	}
	c, err := net.FileConn(f)
	f.Close()
	if err != nil {
		return
	}
	h.BluetoothConn(c, initiator != 0, C.GoString(name))
}
