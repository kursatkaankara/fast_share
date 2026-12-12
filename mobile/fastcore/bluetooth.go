package fastcore

import (
	"net"
	"os"
	"sync"

	"github.com/kursatkaankara/fast_share/core"
)

// Bluetooth is the Bluetooth LE driver implemented by the Android app. The
// engine finds nearby devices through a GATT service and exchanges data over
// an L2CAP channel; see core.BluetoothDriver for the protocol.
type Bluetooth interface {
	// Start turns the driver on. The driver reports to host from now on.
	Start(host *BluetoothHost)
	// Update sets the value of the info characteristic (advertising stops
	// when it is empty) and whether to scan for other devices.
	Update(adv []byte, scan bool)
	// Stop turns the driver off and closes open channels.
	Stop()
}

// BluetoothHost receives the reports of the Bluetooth driver.
type BluetoothHost struct {
	mu   sync.Mutex
	h    core.BluetoothHost
	live bool
}

func (b *BluetoothHost) host() core.BluetoothHost {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.live {
		return nil
	}
	return b.h
}

// State reports the adapter state: "on", "off", "unauthorized",
// "unsupported" or "starting".
func (b *BluetoothHost) State(state string) {
	if h := b.host(); h != nil {
		h.BluetoothState(state)
	}
}

// Peer reports the info characteristic of a nearby device (without the
// leading PSM). It returns true when the driver should open an L2CAP
// channel to it.
func (b *BluetoothHost) Peer(info []byte) bool {
	h := b.host()
	if h == nil || len(info) == 0 || len(info) > 4096 {
		return false
	}
	// The slice is only valid during the call.
	return h.BluetoothPeer(append([]byte(nil), info...))
}

// Conn hands over an open L2CAP channel, bridged to a stream socket whose
// descriptor fd now belongs to Go. initiator is true when this device opened
// the channel; name describes the remote device.
func (b *BluetoothHost) Conn(fd int64, initiator bool, name string) {
	f := os.NewFile(uintptr(fd), "l2cap")
	if f == nil {
		return
	}
	h := b.host()
	if h == nil {
		f.Close()
		return
	}
	c, err := net.FileConn(f)
	f.Close()
	if err != nil {
		return
	}
	h.BluetoothConn(c, initiator, name)
}

// btDriver adapts the app's driver to core.BluetoothDriver.
type btDriver struct {
	bt   Bluetooth
	mu   sync.Mutex
	host *BluetoothHost
}

func (d *btDriver) Start(h core.BluetoothHost) {
	host := &BluetoothHost{h: h, live: true}
	d.mu.Lock()
	d.host = host
	d.mu.Unlock()
	d.bt.Start(host)
}

func (d *btDriver) Update(adv []byte, scan bool) { d.bt.Update(adv, scan) }

func (d *btDriver) Stop() {
	d.mu.Lock()
	host := d.host
	d.host = nil
	d.mu.Unlock()
	if host != nil {
		// Late reports of the stopped driver are dropped.
		host.mu.Lock()
		host.live = false
		host.mu.Unlock()
	}
	d.bt.Stop()
}
