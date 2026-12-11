package dht

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestBencodeRoundTrip(t *testing.T) {
	in := map[string]any{"a": map[string]any{"id": "abc", "n": 42}, "l": []any{"x", int64(-3)}}
	out, err := bdecode(bencode(in))
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if string(bytesGet(dictGet(m, "a"), "id")) != "abc" {
		t.Fatalf("bad decode: %#v", m)
	}
	if _, err := bdecode([]byte("d1:ai1e")); err == nil {
		t.Fatal("expected error for truncated input")
	}
}

type client struct {
	d    *DHT
	conn *net.UDPConn
}

func newClient(t *testing.T, bootstrap []string) *client {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	cl := &client{conn: c}
	cl.d = New(Config{
		Bootstrap: bootstrap,
		Send: func(b []byte, to netip.AddrPort) error {
			_, err := c.WriteToUDPAddrPort(b, to)
			return err
		},
	})
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := c.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			if IsPacket(buf[:n]) {
				cl.d.HandlePacket(append([]byte(nil), buf[:n]...), from)
			}
		}
	}()
	t.Cleanup(func() { c.Close() })
	return cl
}

func TestRendezvous(t *testing.T) {
	fake, err := NewFakeNetwork(30)
	if err != nil {
		t.Fatal(err)
	}
	defer fake.Close()

	var ih ID
	copy(ih[:], "fastshare-test-hash!")
	a := newClient(t, fake.Bootstrap())
	b := newClient(t, fake.Bootstrap())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	nodesA := a.d.GetPeers(ctx, ih, false, nil)
	if len(nodesA) == 0 {
		t.Fatal("no nodes found")
	}
	if n := a.d.Announce(ctx, ih, nodesA); n == 0 {
		t.Fatal("announce failed")
	}
	found := make(chan netip.AddrPort, 10)
	b.d.GetPeers(ctx, ih, false, func(p netip.AddrPort) { found <- p })
	select {
	case p := <-found:
		want := a.conn.LocalAddr().(*net.UDPAddr).AddrPort()
		if p != want {
			t.Fatalf("found %v, want %v", p, want)
		}
	default:
		t.Fatal("peer not found")
	}
	if len(a.d.ExternalAddrs()) == 0 {
		t.Fatal("external address not learned")
	}
}
