package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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
	exerciseSession(t, a, b)
}

func TestSanitize(t *testing.T) {
	cases := map[string]string{
		"../etc/passwd":    ".._etc_passwd",
		"a<b>c.txt":        "a_b_c.txt",
		"nul.txt":          "_nul.txt",
		"  spaced .  ":     "spaced",
		"":                 "dosya",
		"evil‮gpj.exe": "evilgpj.exe",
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
