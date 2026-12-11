package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kursatkaankara/fast_share/dht"
)

type testPeer struct {
	n   *Node
	dir string
	mu  sync.Mutex
	evs []Event
	ch  chan struct{}
}

func (p *testPeer) onEvent(ev Event) {
	p.mu.Lock()
	p.evs = append(p.evs, ev)
	p.mu.Unlock()
	select {
	case p.ch <- struct{}{}:
	default:
	}
}

func (p *testPeer) waitFor(t *testing.T, what string, timeout time.Duration, pred func(Event) bool) Event {
	t.Helper()
	deadline := time.After(timeout)
	seen := 0
	for {
		p.mu.Lock()
		evs := p.evs[seen:]
		seen = len(p.evs)
		p.mu.Unlock()
		for _, e := range evs {
			if pred(e) {
				return e
			}
		}
		select {
		case <-p.ch:
		case <-time.After(50 * time.Millisecond):
		case <-deadline:
			t.Fatalf("timeout waiting for %s (state %+v)", what, p.n.State())
		}
	}
}

func freeUDPPort(t *testing.T) int {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

func newTestPeer(t *testing.T, name string, mod func(*Options)) *testPeer {
	p := &testPeer{dir: t.TempDir(), ch: make(chan struct{}, 1)}
	opts := Options{
		DeviceName: name,
		Platform:   "test",
		Version:    "test",
		Sink:       &DirSink{Dir: func() string { return p.dir }},
		OnEvent:    p.onEvent,
		Logf:       t.Logf,
	}
	mod(&opts)
	n, err := NewNode(opts)
	if err != nil {
		t.Fatal(err)
	}
	p.n = n
	t.Cleanup(n.Close)
	return p
}

func isConnected(e Event) bool { return e.Type == "state" && e.State.Status == StatusConnected }

func exerciseSession(t *testing.T, a, b *testPeer) {
	// text
	if err := a.n.SendText("merhaba dünya"); err != nil {
		t.Fatal(err)
	}
	b.waitFor(t, "text", 5*time.Second, func(e Event) bool {
		return e.Type == "text" && e.Text.Dir == "in" && e.Text.Text == "merhaba dünya"
	})

	// files in both directions at the same time
	data1 := make([]byte, 3<<20+123)
	data2 := make([]byte, 1<<20+7)
	_, _ = rand.Read(data1)
	_, _ = rand.Read(data2)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		errs <- a.n.SendFile(context.Background(), "../../evil/büyük dosya.bin", "klasör/alt", int64(len(data1)), bytes.NewReader(data1))
	}()
	go func() {
		defer wg.Done()
		errs <- b.n.SendFile(context.Background(), "CON.txt", "", int64(len(data2)), bytes.NewReader(data2))
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got1, err := os.ReadFile(filepath.Join(b.dir, "klasör", "alt", ".._.._evil_büyük dosya.bin"))
	if err != nil {
		entries, _ := os.ReadDir(filepath.Join(b.dir, "klasör", "alt"))
		t.Fatalf("read: %v (entries %v)", err, entries)
	}
	if !bytes.Equal(got1, data1) {
		t.Fatal("file 1 corrupted")
	}
	got2, err := os.ReadFile(filepath.Join(a.dir, "_CON.txt"))
	if err != nil || !bytes.Equal(got2, data2) {
		t.Fatalf("file 2: %v", err)
	}
	// same name again gets a unique name
	if err := b.n.SendFile(context.Background(), "CON.txt", "", 3, strings.NewReader("abc")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(a.dir, "_CON (2).txt")); err != nil {
		t.Fatal(err)
	}

	// cancellation by the receiver
	pr, pw := io.Pipe()
	go func() {
		chunk := make([]byte, 64<<10)
		for {
			if _, err := pw.Write(chunk); err != nil {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	done := make(chan error, 1)
	go func() { done <- a.n.SendFile(context.Background(), "sonsuz.bin", "", 1<<40, pr) }()
	ev := b.waitFor(t, "incoming transfer", 5*time.Second, func(e Event) bool {
		return e.Type == "transfer" && e.Transfer.Dir == "in" && e.Transfer.Name == "sonsuz.bin"
	})
	b.n.CancelTransfer(ev.Transfer.ID)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected cancellation error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("sender did not notice cancellation")
	}
	pw.Close()
	time.Sleep(100 * time.Millisecond)
	if left, _ := filepath.Glob(filepath.Join(b.dir, "*sonsuz*")); len(left) != 0 {
		t.Fatalf("partial file left behind: %v", left)
	}
}

func TestLANConnectAndTransfer(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	a := newTestPeer(t, "A", func(o *Options) {
		o.LANPort = portA
		o.LANTargets = []string{fmt.Sprintf("127.0.0.1:%d", portB)}
	})
	b := newTestPeer(t, "B", func(o *Options) {
		o.LANPort = portB
		o.LANTargets = []string{fmt.Sprintf("127.0.0.1:%d", portA)}
	})
	code, err := a.n.GenerateCode()
	if err != nil {
		t.Fatal(err)
	}
	if err := b.n.Join(FormatCode(code)); err != nil {
		t.Fatal(err)
	}
	a.waitFor(t, "A connected", 10*time.Second, isConnected)
	e := b.waitFor(t, "B connected", 10*time.Second, isConnected)
	if e.State.Peer.Name != "A" || e.State.Via != "lan" {
		t.Fatalf("unexpected state %+v", e.State)
	}
	exerciseSession(t, a, b)

	// The connection drops (e.g. Wi-Fi change): both sides reconnect.
	a.n.currentSession().raw.Close()
	a.waitFor(t, "A reconnecting", 5*time.Second, func(e Event) bool { return e.Type == "state" && e.State.Reconnecting })
	waitState := func(p *testPeer, status string) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for p.n.State().Status != status {
			if time.Now().After(deadline) {
				t.Fatalf("%s did not reach %s", p.n.State().DeviceName, status)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	waitState(a, StatusConnected)
	waitState(b, StatusConnected)
	if err := b.n.SendText("tekrar"); err != nil {
		t.Fatal(err)
	}
	a.waitFor(t, "text after reconnect", 5*time.Second, func(e Event) bool { return e.Type == "text" && e.Text.Text == "tekrar" })

	// A disconnects deliberately: B goes idle.
	a.n.Stop()
	b.waitFor(t, "B idle", 5*time.Second, func(e Event) bool { return e.Type == "state" && e.State.Status == StatusIdle })
}

func TestWrongCodeDoesNotConnect(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	a := newTestPeer(t, "A", func(o *Options) {
		o.LANPort = portA
		o.LANTargets = []string{fmt.Sprintf("127.0.0.1:%d", portB)}
	})
	b := newTestPeer(t, "B", func(o *Options) {
		o.LANPort = portB
		o.LANTargets = []string{fmt.Sprintf("127.0.0.1:%d", portA)}
	})
	code, _ := a.n.GenerateCode()
	wrong := fmt.Sprintf("%06d", (atoiTest(code)+1)%1000000)
	if err := b.n.Join(wrong); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)
	if a.n.State().Status == StatusConnected || b.n.State().Status == StatusConnected {
		t.Fatal("connected with a wrong code")
	}
}

func atoiTest(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

func TestInternetConnectViaDHT(t *testing.T) {
	fake, err := dht.NewFakeNetwork(20)
	if err != nil {
		t.Fatal(err)
	}
	defer fake.Close()
	mod := func(o *Options) {
		o.DisableLAN = true
		o.Internet = true
		o.DHTBootstrap = fake.Bootstrap()
	}
	a := newTestPeer(t, "A", mod)
	b := newTestPeer(t, "B", mod)
	code, err := a.n.GenerateCode()
	if err != nil {
		t.Fatal(err)
	}
	if err := b.n.Join(code); err != nil {
		t.Fatal(err)
	}
	a.waitFor(t, "A connected", 30*time.Second, isConnected)
	e := b.waitFor(t, "B connected", 30*time.Second, isConnected)
	if e.State.Peer.Name != "A" {
		t.Fatalf("unexpected peer %+v", e.State.Peer)
	}
	if _, ok := b.n.currentSession().raw.(*quicRaw); !ok {
		t.Fatal("expected a QUIC connection")
	}
	// Both test nodes have the same address (127.0.0.1), like two devices
	// behind one router: they must be reported as being on the same network,
	// not "on the Internet".
	// Only the node that found the other one through the DHT reports it.
	sameNet := func(p *testPeer) bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, e := range p.evs {
			if e.Type == "state" && strings.Contains(e.State.Detail, "aynı ağda") {
				return true
			}
			if e.Type == "state" && strings.Contains(e.State.Detail, "İnternette bir cihaz") {
				t.Errorf("%s: peer behind the same address reported as on the Internet", e.State.DeviceName)
			}
		}
		return false
	}
	if !sameNet(a) && !sameNet(b) {
		t.Fatal("same network not detected")
	}
	exerciseSession(t, a, b)

	// A disconnects deliberately: B goes idle instead of reconnecting. Over
	// QUIC the bye frame itself is usually lost when the connection closes.
	a.n.Stop()
	b.waitFor(t, "B idle", 5*time.Second, func(e Event) bool { return e.Type == "state" && e.State.Status == StatusIdle })
	b.waitFor(t, "bye notice", time.Second, func(e Event) bool {
		return e.Type == "notice" && strings.Contains(e.Notice.Message, "bağlantıyı kapattı")
	})
}

func TestSanitize(t *testing.T) {
	cases := map[string]string{
		"../etc/passwd": ".._etc_passwd",
		"a<b>c.txt":     "a_b_c.txt",
		"nul.txt":       "_nul.txt",
		"  spaced .  ":  "spaced",
		"":              "dosya",
		"evil‮gpj.exe":  "evilgpj.exe",
	}
	for in, want := range cases {
		if got := SanitizeName(in); got != want {
			t.Errorf("SanitizeName(%q) = %q, want %q", in, got, want)
		}
	}
	if got := SanitizeRelPath(`..\..\a/./b/../c`); got != "a/b/c" {
		t.Errorf("SanitizeRelPath = %q", got)
	}
}

func TestCodes(t *testing.T) {
	for i := 0; i < 100; i++ {
		c := GenerateCode()
		if n, err := NormalizeCode(FormatCode(c)); err != nil || n != c {
			t.Fatalf("code %q -> %q, %v", c, n, err)
		}
	}
	if _, err := NormalizeCode("12345"); err == nil {
		t.Fatal("short code accepted")
	}
	if _, err := NormalizeCode("12a456"); err == nil {
		t.Fatal("letters accepted")
	}
	k1, k2 := deriveKeys("123456"), deriveKeys("123457")
	if k1.lanTag == k2.lanTag || k1.infoHash == k2.infoHash {
		t.Fatal("keys collide")
	}
}

// connectLAN pairs two test peers over the loopback "local network".
func connectLAN(t *testing.T, modB func(*Options)) (*testPeer, *testPeer) {
	t.Helper()
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	a := newTestPeer(t, "A", func(o *Options) {
		o.LANPort = portA
		o.LANTargets = []string{fmt.Sprintf("127.0.0.1:%d", portB)}
	})
	b := newTestPeer(t, "B", func(o *Options) {
		o.LANPort = portB
		o.LANTargets = []string{fmt.Sprintf("127.0.0.1:%d", portA)}
		if modB != nil {
			modB(o)
		}
	})
	code, err := a.n.GenerateCode()
	if err != nil {
		t.Fatal(err)
	}
	if err := b.n.Join(code); err != nil {
		t.Fatal(err)
	}
	a.waitFor(t, "A connected", 10*time.Second, isConnected)
	b.waitFor(t, "B connected", 10*time.Second, isConnected)
	return a, b
}

func TestLargeTexts(t *testing.T) {
	a, b := connectLAN(t, nil)
	// Close to the 1 MB limit and made of characters that JSON escapes by
	// default: this used to grow above the frame limit and drop the
	// connection.
	big := strings.Repeat("<a&b>", (maxTextLen-16)/5)
	if err := a.n.SendText(big); err != nil {
		t.Fatal(err)
	}
	b.waitFor(t, "big text", 10*time.Second, func(e Event) bool {
		return e.Type == "text" && e.Text.Dir == "in" && e.Text.Text == big
	})
	// Control characters still expand six times: refused locally, and the
	// connection stays up.
	if err := a.n.SendText(strings.Repeat("\x01", maxTextLen-16)); !errors.Is(err, errTextTooLong) {
		t.Fatalf("expected errTextTooLong, got %v", err)
	}
	if err := a.n.SendText("hâlâ bağlı"); err != nil {
		t.Fatal(err)
	}
	b.waitFor(t, "text after refused one", 5*time.Second, func(e Event) bool {
		return e.Type == "text" && e.Text.Text == "hâlâ bağlı"
	})
	if st := b.n.State(); st.Status != StatusConnected || st.Reconnecting {
		t.Fatalf("connection dropped: %+v", st)
	}
}

// stuckSink never finishes writing, like a receiver that stopped reading.
type stuckSink struct{ release chan struct{} }
type stuckWriter struct{ release chan struct{} }

func (s stuckSink) Create(IncomingFile) (FileWriter, error) { return stuckWriter(s), nil }
func (w stuckWriter) Write(p []byte) (int, error)           { <-w.release; return len(p), nil }
func (stuckWriter) Commit() (string, error)                 { return "", nil }
func (stuckWriter) Abort()                                  {}

func TestStopDoesNotHangOnStuckPeer(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	a, _ := connectLAN(t, func(o *Options) { o.Sink = stuckSink{release} })
	sendErr := make(chan error, 1)
	go func() { sendErr <- a.n.SendFile(context.Background(), "x.bin", "", -1, zeroReader{}) }()
	time.Sleep(time.Second) // let the socket buffers fill up
	start := time.Now()
	stopped := make(chan struct{})
	go func() { a.n.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("Stop blocked behind a stuck file transfer")
	}
	t.Logf("Stop took %v", time.Since(start))
	select {
	case err := <-sendErr:
		if err == nil {
			t.Fatal("transfer reported success")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("sender not released")
	}
	if st := a.n.State(); st.Status != StatusIdle {
		t.Fatalf("not idle: %+v", st)
	}
}

func TestWrongCodeAttemptsAreLimited(t *testing.T) {
	a := newTestPeer(t, "A", func(o *Options) { o.DisableLAN = true })
	code, err := a.n.GenerateCode()
	if err != nil {
		t.Fatal(err)
	}
	guess := 0
	for i := 0; i < maxAuthFailures; i++ {
		if a.n.State().Status != StatusSearching {
			t.Fatalf("search stopped after %d attempts", i)
		}
		// An attacker that knows our TCP port (it is in the discovery
		// broadcasts) tries codes one after another.
		g := fmt.Sprintf("%06d", guess)
		if g == code {
			guess++
			g = fmt.Sprintf("%06d", guess)
		}
		guess++
		c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", a.n.tcpPort))
		if err != nil {
			t.Fatal(err)
		}
		tc := tls.Client(c, clientTLS())
		if err := tc.Handshake(); err != nil {
			t.Fatal(err)
		}
		if _, err := authenticate(&tlsRaw{Conn: tc, isInit: true}, g, PeerInfo{Instance: "attacker", Proto: ProtocolVersion}); !errors.Is(err, errWrongCode) {
			t.Fatalf("attempt %d: %v", i, err)
		}
		tc.Close()
	}
	a.waitFor(t, "search stopped", 5*time.Second, func(e Event) bool {
		return e.Type == "state" && e.State.Status == StatusIdle
	})
	a.waitFor(t, "error notice", time.Second, func(e Event) bool {
		return e.Type == "notice" && e.Notice.Level == "error"
	})
}

func TestCleanDeviceName(t *testing.T) {
	long := strings.Repeat("ş", 40) // 80 bytes
	got := cleanDeviceName("  " + long + "  ")
	if len(got) > maxDeviceName || !utf8.ValidString(got) || got != strings.Repeat("ş", 32) {
		t.Fatalf("cleanDeviceName = %q (%d bytes)", got, len(got))
	}
	if got := cleanDeviceName("  Kürşat'ın telefonu "); got != "Kürşat'ın telefonu" {
		t.Fatalf("cleanDeviceName = %q", got)
	}
}

func TestSweepTargets(t *testing.T) {
	pfx := func(s string) netip.Prefix { return netip.MustParsePrefix(s) }
	got := sweepTargets([]netip.Prefix{pfx("192.168.1.20/24")}, 47821)
	if len(got) != 253 {
		t.Fatalf("/24: %d targets", len(got))
	}
	for _, a := range got {
		ip := a.Addr().As4()
		if ip[3] == 0 || ip[3] == 255 || ip[3] == 20 || ip[2] != 1 || a.Port() != 47821 {
			t.Fatalf("bad target %v", a)
		}
	}
	// Large private subnets: only the /24 around the own address.
	got = sweepTargets([]netip.Prefix{pfx("10.0.5.7/16")}, 1)
	if len(got) != 253 || got[0].Addr() != netip.MustParseAddr("10.0.5.1") {
		t.Fatalf("/16: %d targets, first %v", len(got), got[0])
	}
	// Public, carrier NAT and loopback ranges and point-to-point links are
	// never swept.
	if got := sweepTargets([]netip.Prefix{pfx("100.64.1.2/24"), pfx("8.8.8.1/24"), pfx("127.0.0.1/8"), pfx("192.168.9.1/32")}, 1); len(got) != 0 {
		t.Fatalf("unexpected targets %v", got)
	}
	// Two addresses in one subnet: no duplicates, neither own address.
	got = sweepTargets([]netip.Prefix{pfx("192.168.1.20/24"), pfx("192.168.1.21/24")}, 1)
	if len(got) != 252 {
		t.Fatalf("duplicates: %d targets", len(got))
	}
}

func TestSendStats(t *testing.T) {
	var st sendStats
	st.add(nil)
	st.add(&net.OpError{Op: "write", Err: os.NewSyscallError("sendto", syscall.EHOSTUNREACH)})
	st.add(os.NewSyscallError("sendto", syscall.EPERM))
	st.add(errors.New("other"))
	if st.ok != 1 || st.denied != 2 {
		t.Fatalf("%+v", st)
	}
}
