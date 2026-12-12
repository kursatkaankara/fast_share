package core

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"net"
	"sync"
	"testing"
	"time"
)

// fakeAir connects fake Bluetooth drivers: what one advertises, the others
// see when they scan, and connections are TCP loopback pairs.
type fakeAir struct {
	mu      sync.Mutex
	drivers []*fakeBT
}

type fakeBT struct {
	air  *fakeAir
	name string

	mu     sync.Mutex
	host   BluetoothHost
	on     bool
	adv    []byte
	scan   bool
	stop   chan struct{}
	starts int
	stops  int
}

func (a *fakeAir) add(name string) *fakeBT {
	d := &fakeBT{air: a, name: name}
	a.mu.Lock()
	a.drivers = append(a.drivers, d)
	a.mu.Unlock()
	return d
}

func (a *fakeAir) others(me *fakeBT) []*fakeBT {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []*fakeBT
	for _, d := range a.drivers {
		if d != me {
			out = append(out, d)
		}
	}
	return out
}

func (d *fakeBT) Start(h BluetoothHost) {
	d.mu.Lock()
	d.host, d.on = h, true
	d.starts++
	d.stop = make(chan struct{})
	stop := d.stop
	d.mu.Unlock()
	go h.BluetoothState(BTOn)
	go d.scanLoop(stop)
}

func (d *fakeBT) Update(adv []byte, scan bool) {
	d.mu.Lock()
	d.adv, d.scan = bytes.Clone(adv), scan
	d.mu.Unlock()
}

func (d *fakeBT) Stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.on {
		close(d.stop)
		d.on, d.adv, d.scan = false, nil, false
		d.stops++
	}
}

func (d *fakeBT) counts() (int, int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.starts, d.stops
}

func (d *fakeBT) scanLoop(stop chan struct{}) {
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		d.mu.Lock()
		scan, host := d.scan, d.host
		d.mu.Unlock()
		if !scan {
			continue
		}
		for _, o := range d.air.others(d) {
			o.mu.Lock()
			adv, oh, on := bytes.Clone(o.adv), o.host, o.on
			o.mu.Unlock()
			if !on || adv == nil || !host.BluetoothPeer(adv) {
				continue
			}
			c1, c2, err := tcpPair()
			if err != nil {
				continue
			}
			go oh.BluetoothConn(c2, false, d.name)
			go host.BluetoothConn(c1, true, o.name)
		}
	}
}

func tcpPair() (net.Conn, net.Conn, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	defer ln.Close()
	ch := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			ch <- nil
			return
		}
		ch <- c
	}()
	c1, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		return nil, nil, err
	}
	c2 := <-ch
	if c2 == nil {
		c1.Close()
		return nil, nil, net.ErrClosed
	}
	return c1, c2, nil
}

// fastBT shortens the Bluetooth timings for tests.
func fastBT(t *testing.T) {
	dial, retry, active := btDialDelay, btRetry, btActiveSearch
	btDialDelay, btRetry = time.Second, 2*time.Second
	t.Cleanup(func() { btDialDelay, btRetry, btActiveSearch = dial, retry, active })
}

func newBTPeer(t *testing.T, air *fakeAir, name, dataDir string) (*testPeer, *fakeBT) {
	drv := air.add(name)
	p := newTestPeer(t, name, func(o *Options) {
		o.DisableLAN = true
		o.DataDir = dataDir
		o.Transport = TransportBluetooth
		o.Bluetooth = drv
	})
	return p, drv
}

func waitStatus(t *testing.T, p *testPeer, status string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for p.n.State().Status != status {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not reach %s (state %+v)", p.n.State().DeviceName, status, p.n.State())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestBluetoothPairingAndReconnect(t *testing.T) {
	fastBT(t)
	air := &fakeAir{}
	dirA, dirB := t.TempDir(), t.TempDir()
	a, _ := newBTPeer(t, air, "A", dirA)
	b, _ := newBTPeer(t, air, "B", dirB)

	st := a.n.State()
	if st.Transport != TransportBluetooth || st.Status != StatusIdle || len(st.Paired) != 0 || !st.BTSupported {
		t.Fatalf("unexpected initial state %+v", st)
	}
	a.waitFor(t, "bluetooth on", 5*time.Second, func(e Event) bool { return e.Type == "state" && e.State.Bluetooth == BTOn })

	// Pair once with a code.
	code, err := a.n.GenerateCode()
	if err != nil {
		t.Fatal(err)
	}
	if err := b.n.Join(code); err != nil {
		t.Fatal(err)
	}
	a.waitFor(t, "A connected", 10*time.Second, isConnected)
	e := b.waitFor(t, "B connected", 10*time.Second, isConnected)
	if e.State.Via != "bluetooth" || e.State.Peer.Name != "A" || e.State.Remote != "A" {
		t.Fatalf("unexpected state %+v", e.State)
	}
	pa, pb := a.n.PairedDevices(), b.n.PairedDevices()
	if len(pa) != 1 || len(pb) != 1 || pa[0].Name != "B" || pb[0].Name != "A" {
		t.Fatalf("paired devices: %+v / %+v", pa, pb)
	}
	exerciseSession(t, a, b)

	// The connection drops: both reconnect with the stored pairing.
	a.n.currentSession().raw.Close()
	a.waitFor(t, "A reconnecting", 5*time.Second, func(e Event) bool { return e.Type == "state" && e.State.Reconnecting })
	waitStatus(t, a, StatusConnected, 15*time.Second)
	waitStatus(t, b, StatusConnected, 15*time.Second)
	if a.n.State().Code != "" {
		t.Fatal("reconnection should not use the code")
	}
	if err := b.n.SendText("tekrar"); err != nil {
		t.Fatal(err)
	}
	a.waitFor(t, "text after reconnect", 5*time.Second, func(e Event) bool { return e.Type == "text" && e.Text.Text == "tekrar" })

	// A disconnects deliberately: nobody reconnects by itself...
	a.n.Stop()
	b.waitFor(t, "B idle", 5*time.Second, func(e Event) bool { return e.Type == "state" && e.State.Status == StatusIdle })
	time.Sleep(1500 * time.Millisecond)
	if a.n.State().Status != StatusIdle || b.n.State().Status != StatusIdle {
		t.Fatalf("reconnected after a deliberate disconnect: %s / %s", a.n.State().Status, b.n.State().Status)
	}
	// ...but A stays reachable and B can connect again without a code.
	if err := b.n.ConnectPaired(); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, b, StatusConnected, 10*time.Second)
	waitStatus(t, a, StatusConnected, 10*time.Second)

	// Both programs restart: they find each other by themselves.
	a.n.Close()
	b.n.Close()
	a2, _ := newBTPeer(t, air, "A", dirA)
	b2, _ := newBTPeer(t, air, "B", dirB)
	waitStatus(t, a2, StatusConnected, 15*time.Second)
	waitStatus(t, b2, StatusConnected, 15*time.Second)
	if p := a2.n.State().Paired; len(p) != 1 || p[0].Name != "B" || p[0].LastSeen == 0 {
		t.Fatalf("paired devices after restart: %+v", p)
	}
	if err := a2.n.SendText("yeniden başladık"); err != nil {
		t.Fatal(err)
	}
	b2.waitFor(t, "text after restart", 5*time.Second, func(e Event) bool { return e.Type == "text" && e.Text.Text == "yeniden başladık" })

	// Forgetting the device closes the connection; B cannot come back.
	a2.n.ForgetDevice(pa[0].ID)
	b2.waitFor(t, "B idle after forget", 5*time.Second, func(e Event) bool { return e.Type == "state" && e.State.Status == StatusIdle })
	if err := b2.n.ConnectPaired(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	if a2.n.State().Status == StatusConnected || b2.n.State().Status == StatusConnected {
		t.Fatal("a forgotten device connected")
	}
	if len(a2.n.PairedDevices()) != 0 {
		t.Fatal("device not forgotten")
	}
}

func TestBluetoothWrongCode(t *testing.T) {
	fastBT(t)
	air := &fakeAir{}
	a, _ := newBTPeer(t, air, "A", t.TempDir())
	b, _ := newBTPeer(t, air, "B", t.TempDir())
	code, err := a.n.GenerateCode()
	if err != nil {
		t.Fatal(err)
	}
	wrong := code[:5] + string('0'+(code[5]-'0'+1)%10)
	if err := b.n.Join(wrong); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	if a.n.State().Status == StatusConnected || b.n.State().Status == StatusConnected {
		t.Fatal("connected with a wrong code")
	}
	if len(a.n.PairedDevices()) != 0 || len(b.n.PairedDevices()) != 0 {
		t.Fatal("paired with a wrong code")
	}
}

func TestBluetoothUnsupported(t *testing.T) {
	p := newTestPeer(t, "A", func(o *Options) {
		o.DisableLAN = true
		o.Transport = TransportBluetooth
	})
	st := p.n.State()
	if st.Bluetooth != BTUnsupported || st.BTSupported {
		t.Fatalf("state %+v", st)
	}
	if _, err := p.n.GenerateCode(); err == nil {
		t.Fatal("pairing should fail without Bluetooth support")
	}
	if err := p.n.ConnectPaired(); err == nil {
		t.Fatal("connecting should fail without Bluetooth support")
	}
	if err := p.n.SetTransport(TransportNetwork); err != nil {
		t.Fatal(err)
	}
	if _, err := p.n.GenerateCode(); err != nil {
		t.Fatal(err)
	}
	if st := p.n.State(); st.Status != StatusSearching || st.Transport != TransportNetwork || st.Bluetooth != "" {
		t.Fatalf("state %+v", st)
	}
	if err := p.n.SetTransport("usb"); err == nil {
		t.Fatal("unknown transport accepted")
	}
}

func TestBluetoothTransportSwitch(t *testing.T) {
	air := &fakeAir{}
	drv := air.add("A")
	p := newTestPeer(t, "A", func(o *Options) {
		o.DisableLAN = true
		o.DataDir = t.TempDir()
		o.Bluetooth = drv
	})
	time.Sleep(200 * time.Millisecond)
	if starts, _ := drv.counts(); starts != 0 {
		t.Fatal("driver started in network mode")
	}
	if err := p.n.SetTransport(TransportBluetooth); err != nil {
		t.Fatal(err)
	}
	p.waitFor(t, "bluetooth on", 5*time.Second, func(e Event) bool {
		return e.Type == "state" && e.State.Transport == TransportBluetooth && e.State.Bluetooth == BTOn
	})
	// Without paired devices there is nothing to advertise.
	drv.mu.Lock()
	adv := drv.adv
	drv.mu.Unlock()
	if adv != nil {
		t.Fatal("advertising without paired devices")
	}
	if _, err := p.n.GenerateCode(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		drv.mu.Lock()
		adv, scan := drv.adv, drv.scan
		drv.mu.Unlock()
		if i, ok := parseBTInfo(adv); ok && scan && i.flags&btFlagPairing != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("pairing search not advertised")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := p.n.SetTransport(TransportNetwork); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		if _, stops := drv.counts(); stops == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("driver not stopped in network mode")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st := p.n.State(); st.Status != StatusIdle || st.Transport != TransportNetwork {
		t.Fatalf("state %+v", st)
	}
}

func TestBTInfo(t *testing.T) {
	var inst [16]byte
	_, _ = rand.Read(inst[:])
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	in := btInfo{instance: inst, flags: btFlagPaired | btFlagScanning, tokens: [][]byte{advToken(secret, inst[:]), {1, 2, 3, 4}}}
	out, ok := parseBTInfo(encodeBTInfo(in))
	if !ok || out.instance != inst || out.flags != in.flags || len(out.tokens) != 2 || !bytes.Equal(out.tokens[0], in.tokens[0]) {
		t.Fatalf("round trip: %+v %v", out, ok)
	}
	pin := btInfo{instance: inst, flags: btFlagPairing, tag: []byte("12345678")}
	pout, ok := parseBTInfo(encodeBTInfo(pin))
	if !ok || string(pout.tag) != "12345678" || len(pout.tokens) != 0 {
		t.Fatalf("pairing round trip: %+v %v", pout, ok)
	}
	full := encodeBTInfo(in)
	for i := 0; i < len(full); i++ {
		parseBTInfo(full[:i]) // must not panic
	}
	for _, b := range [][]byte{nil, {2}, append([]byte{1}, make([]byte, 17)...), append(append([]byte{1}, make([]byte, 17)...), 1, 200)} {
		if _, ok := parseBTInfo(b); ok {
			t.Fatalf("accepted %x", b)
		}
	}
}

// A device that is not paired is rejected before any PAKE runs.
func TestBluetoothRejectsUnknownDevice(t *testing.T) {
	fastBT(t)
	air := &fakeAir{}
	a, _ := newBTPeer(t, air, "A", t.TempDir())
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	a.n.paired.add(PairedDevice{ID: "x", Name: "X", Secret: secret, Added: 1})
	a.n.Stop() // passive: accepts paired devices
	time.Sleep(100 * time.Millisecond)

	try := func(h btHello) btAccept {
		t.Helper()
		c1, c2, err := tcpPair()
		if err != nil {
			t.Fatal(err)
		}
		defer c1.Close()
		a.n.BluetoothConn(c2, false, "attacker")
		tc := tls.Client(c1, clientTLS())
		_ = tc.SetDeadline(time.Now().Add(5 * time.Second))
		if err := tc.Handshake(); err != nil {
			t.Fatal(err)
		}
		if err := writeJSONFrame(tc, frBTHello, h); err != nil {
			t.Fatal(err)
		}
		p, err := expectFrame(tc, frBTAccept)
		if err != nil {
			t.Fatal(err)
		}
		var acc btAccept
		if err := json.Unmarshal(p, &acc); err != nil {
			t.Fatal(err)
		}
		return acc
	}
	if acc := try(btHello{Mode: "paired", Tokens: [][]byte{make([]byte, 16)}}); acc.OK {
		t.Fatal("unknown device accepted")
	}
	if acc := try(btHello{Mode: "pair"}); acc.OK {
		t.Fatal("pairing accepted without a code")
	}
	if a.n.State().Status != StatusIdle {
		t.Fatal("state changed")
	}
}
