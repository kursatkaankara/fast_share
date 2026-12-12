package dht

import (
	"crypto/rand"
	"net"
	"net/netip"
	"sort"
	"sync"
)

// FakeNetwork is a tiny in-process DHT made of a few nodes listening on
// localhost. It is used by tests to exercise the rendezvous logic without
// touching the real Internet.
type FakeNetwork struct {
	mu    sync.Mutex
	nodes []*fakeNode
	peers map[ID]map[netip.AddrPort]bool
}

type fakeNode struct {
	id   ID
	conn *net.UDPConn
	addr netip.AddrPort
}

// NewFakeNetwork starts n fake DHT nodes reachable at 127.0.0.1.
func NewFakeNetwork(n int) (*FakeNetwork, error) {
	f := &FakeNetwork{peers: map[ID]map[netip.AddrPort]bool{}}
	for i := 0; i < n; i++ {
		c, err := listenTestUDP()
		if err != nil {
			f.Close()
			return nil, err
		}
		port := uint16(c.LocalAddr().(*net.UDPAddr).Port)
		fn := &fakeNode{conn: c, addr: netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), port)}
		_, _ = rand.Read(fn.id[:])
		f.nodes = append(f.nodes, fn)
	}
	for _, fn := range f.nodes {
		go f.serve(fn)
	}
	return f, nil
}

// listenTestUDP opens a UDP socket on every address, the way the program
// itself does (dual-stack [::]:0, or 0.0.0.0:0 without IPv6), and is
// reached at 127.0.0.1.
//
// Binding 127.0.0.1:0 instead is not safe: macOS hands out to a dual-stack
// wildcard socket a port that a 127.0.0.1 socket already holds, and then
// delivers packets sent to 127.0.0.1 on that port to the more specific
// socket. A fake node sharing a port with a test node stole the DHT replies
// meant for it, and the test node never found anybody. Two wildcard sockets
// can never share a port, so the kernel avoids that.
func listenTestUDP() (*net.UDPConn, error) {
	c, err := net.ListenUDP("udp", &net.UDPAddr{})
	if err != nil {
		c, err = net.ListenUDP("udp4", &net.UDPAddr{})
	}
	return c, err
}

// Bootstrap returns the address of the first node, as host:port.
func (f *FakeNetwork) Bootstrap() []string {
	return []string{f.nodes[0].addr.String()}
}

// Close stops all nodes.
func (f *FakeNetwork) Close() {
	for _, n := range f.nodes {
		n.conn.Close()
	}
}

func (f *FakeNetwork) closest(target ID) []byte {
	list := append([]*fakeNode(nil), f.nodes...)
	sort.Slice(list, func(i, j int) bool {
		return less(list[i].id.xor(target), list[j].id.xor(target))
	})
	var b []byte
	for i, n := range list {
		if i == kBucket {
			break
		}
		b = append(b, n.id[:]...)
		b = append(b, CompactAddr(n.addr)...)
	}
	return b
}

func (f *FakeNetwork) serve(n *fakeNode) {
	buf := make([]byte, 2048)
	for {
		l, from, err := n.conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			return
		}
		// A dual-stack socket reports IPv4 senders as ::ffff:a.b.c.d.
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		v, err := bdecode(buf[:l])
		if err != nil {
			continue
		}
		m, _ := v.(map[string]any)
		if string(bytesGet(m, "y")) != "q" {
			continue
		}
		a := dictGet(m, "a")
		r := map[string]any{"id": n.id[:]}
		var ih ID
		copy(ih[:], bytesGet(a, "info_hash"))
		switch string(bytesGet(m, "q")) {
		case "ping":
		case "find_node":
			var t ID
			copy(t[:], bytesGet(a, "target"))
			r["nodes"] = f.closest(t)
		case "get_peers":
			r["nodes"] = f.closest(ih)
			r["token"] = "tok"
			f.mu.Lock()
			var vals []any
			for p := range f.peers[ih] {
				vals = append(vals, CompactAddr(p))
			}
			f.mu.Unlock()
			if len(vals) > 0 {
				r["values"] = vals
			}
		case "announce_peer":
			port := from.Port()
			if implied, _ := a["implied_port"].(int64); implied == 0 {
				p, _ := a["port"].(int64)
				port = uint16(p)
			}
			f.mu.Lock()
			if f.peers[ih] == nil {
				f.peers[ih] = map[netip.AddrPort]bool{}
			}
			f.peers[ih][netip.AddrPortFrom(from.Addr(), port)] = true
			f.mu.Unlock()
		default:
			continue
		}
		resp := map[string]any{"t": bytesGet(m, "t"), "y": "r", "r": r, "ip": CompactAddr(from)}
		_, _ = n.conn.WriteToUDPAddrPort(bencode(resp), from)
	}
}
