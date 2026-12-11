// Package dht implements a small client for the BitTorrent Mainline DHT
// (BEP 5, with IPv6 support from BEP 32). FastShare uses the public DHT only
// as a decentralised rendezvous point: both peers announce themselves under
// an info-hash derived from the pairing code and look each other up. No file
// data ever goes through the DHT and there is no central server.
package dht

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"sync"
	"time"
)

// DefaultBootstrap lists well known public DHT routers.
var DefaultBootstrap = []string{
	"router.bittorrent.com:6881",
	"dht.transmissionbt.com:6881",
	"router.utorrent.com:6881",
	"dht.libtorrent.org:25401",
	"dht.aelitis.com:6881",
}

// fallbackBootstrap is used when DNS resolution is not possible at all.
var fallbackBootstrap = []string{
	"67.215.246.10:6881",
	"87.98.162.88:6881",
	"82.221.103.244:6881",
	"185.157.221.247:25401",
}

const (
	kBucket      = 8
	alpha        = 6
	queryTimeout = 2500 * time.Millisecond
)

// ID is a 160-bit DHT identifier.
type ID [20]byte

func (a ID) xor(b ID) (r ID) {
	for i := range a {
		r[i] = a[i] ^ b[i]
	}
	return
}

func less(a, b ID) bool { return bytes.Compare(a[:], b[:]) < 0 }

// Config configures a DHT client.
type Config struct {
	// Send transmits a raw UDP datagram through the shared socket.
	Send func(b []byte, to netip.AddrPort) error
	// Bootstrap is a list of host:port routers. Defaults to DefaultBootstrap.
	Bootstrap []string
	// Resolve resolves host names. Defaults to net.DefaultResolver.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// Logf receives debug output (optional).
	Logf func(format string, args ...any)
}

// DHT is a minimal, read-only Mainline DHT node.
type DHT struct {
	cfg Config
	id  ID

	mu       sync.Mutex
	pending  map[string]chan *message
	tid      uint16
	known    map[netip.AddrPort]ID // nodes that answered us recently
	external map[bool]netip.AddrPort
	extra    []netip.AddrPort
}

// New creates a DHT client.
func New(cfg Config) *DHT {
	d := &DHT{
		cfg:      cfg,
		pending:  map[string]chan *message{},
		known:    map[netip.AddrPort]ID{},
		external: map[bool]netip.AddrPort{},
	}
	if len(d.cfg.Bootstrap) == 0 {
		d.cfg.Bootstrap = DefaultBootstrap
	}
	_, _ = rand.Read(d.id[:])
	return d
}

func (d *DHT) logf(format string, args ...any) {
	if d.cfg.Logf != nil {
		d.cfg.Logf(format, args...)
	}
}

// AddNodes seeds the client with previously known good nodes.
func (d *DHT) AddNodes(nodes []netip.AddrPort) {
	d.mu.Lock()
	d.extra = append(d.extra, nodes...)
	d.mu.Unlock()
}

// KnownNodes returns the addresses of nodes that answered recently (for caching).
func (d *DHT) KnownNodes() []netip.AddrPort {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]netip.AddrPort, 0, len(d.known))
	for a := range d.known {
		out = append(out, a)
	}
	return out
}

// ExternalAddrs returns our public addresses as reported by other nodes (BEP 42).
func (d *DHT) ExternalAddrs() []netip.AddrPort {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []netip.AddrPort
	for _, a := range d.external {
		out = append(out, a)
	}
	return out
}

// IsPacket reports whether a datagram looks like a KRPC (DHT) message.
// QUIC packets are encrypted and will practically never match.
func IsPacket(b []byte) bool {
	if len(b) < 12 || b[0] != 'd' || b[len(b)-1] != 'e' {
		return false
	}
	return bytes.Contains(b, []byte("1:y1:"))
}

type message struct {
	from netip.AddrPort
	dict map[string]any
}

// HandlePacket processes an incoming DHT datagram. It returns false if the
// packet could not be parsed as a KRPC message.
func (d *DHT) HandlePacket(b []byte, from netip.AddrPort) bool {
	v, err := bdecode(b)
	if err != nil {
		return false
	}
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
	switch string(bytesGet(m, "y")) {
	case "r", "e":
		tid := string(bytesGet(m, "t"))
		d.mu.Lock()
		ch := d.pending[tid]
		delete(d.pending, tid)
		d.mu.Unlock()
		if ch != nil {
			ch <- &message{from: from, dict: m}
		}
	case "q":
		d.answerQuery(m, from)
	default:
		return false
	}
	return true
}

// answerQuery replies minimally to queries from other nodes. We announce
// ourselves as read-only (BEP 43) so queries should be rare.
func (d *DHT) answerQuery(m map[string]any, from netip.AddrPort) {
	r := map[string]any{"id": d.id[:]}
	switch string(bytesGet(m, "q")) {
	case "ping", "announce_peer":
	case "find_node", "get_peers":
		r["nodes"] = ""
		r["token"] = "fs"
	default:
		return
	}
	resp := map[string]any{"t": bytesGet(m, "t"), "y": "r", "r": r}
	_ = d.cfg.Send(bencode(resp), from)
}

var errTimeout = errors.New("dht: timeout")

func (d *DHT) query(ctx context.Context, to netip.AddrPort, method string, args map[string]any) (map[string]any, error) {
	args["id"] = d.id[:]
	d.mu.Lock()
	d.tid++
	var t [2]byte
	binary.BigEndian.PutUint16(t[:], d.tid)
	tid := string(t[:])
	ch := make(chan *message, 1)
	d.pending[tid] = ch
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.pending, tid)
		d.mu.Unlock()
	}()
	msg := map[string]any{"t": tid, "y": "q", "q": method, "a": args, "ro": 1, "v": "FS01"}
	if err := d.cfg.Send(bencode(msg), to); err != nil {
		return nil, err
	}
	timer := time.NewTimer(queryTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		d.mu.Lock()
		delete(d.known, to)
		d.mu.Unlock()
		return nil, errTimeout
	case resp := <-ch:
		if string(bytesGet(resp.dict, "y")) == "e" {
			return nil, errors.New("dht: error response")
		}
		r := dictGet(resp.dict, "r")
		if r == nil {
			return nil, errors.New("dht: bad response")
		}
		var id ID
		if idb := bytesGet(r, "id"); len(idb) == 20 {
			copy(id[:], idb)
		}
		d.mu.Lock()
		if len(d.known) < 512 {
			d.known[to] = id
		}
		if ip := bytesGet(resp.dict, "ip"); ip != nil {
			if ap, ok := parseCompactAddr(ip); ok {
				d.external[ap.Addr().Is4()] = ap
			}
		}
		d.mu.Unlock()
		return r, nil
	}
}

// Node is a DHT node that answered a get_peers query.
type Node struct {
	Addr  netip.AddrPort
	ID    ID
	Token []byte
}

type candidate struct {
	addr      netip.AddrPort
	id        ID
	hasID     bool
	queried   bool
	responded bool
	failed    bool
	token     []byte
}

func (d *DHT) resolveBootstrap(ctx context.Context, v6 bool) []netip.AddrPort {
	var out []netip.AddrPort
	resolve := d.cfg.Resolve
	if resolve == nil {
		resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	type res struct{ addrs []netip.AddrPort }
	ch := make(chan res, len(d.cfg.Bootstrap))
	for _, hp := range d.cfg.Bootstrap {
		go func(hp string) {
			host, portS, err := net.SplitHostPort(hp)
			if err != nil {
				ch <- res{}
				return
			}
			port, _ := strconv.Atoi(portS)
			if ip, err := netip.ParseAddr(host); err == nil {
				ch <- res{[]netip.AddrPort{netip.AddrPortFrom(ip, uint16(port))}}
				return
			}
			rctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			ips, err := resolve(rctx, host)
			if err != nil {
				ch <- res{}
				return
			}
			var r res
			for _, ip := range ips {
				r.addrs = append(r.addrs, netip.AddrPortFrom(ip.Unmap(), uint16(port)))
			}
			ch <- r
		}(hp)
	}
	for range d.cfg.Bootstrap {
		r := <-ch
		for _, a := range r.addrs {
			if a.Addr().Is6() == v6 {
				out = append(out, a)
			}
		}
	}
	if len(out) == 0 && !v6 {
		for _, s := range fallbackBootstrap {
			if ap, err := netip.ParseAddrPort(s); err == nil {
				out = append(out, ap)
			}
		}
	}
	return out
}

// GetPeers performs an iterative get_peers lookup for infoHash over the given
// address family. Every peer found is reported to onPeer (possibly more than
// once). It returns the closest responding nodes together with their tokens,
// which can be used to announce.
func (d *DHT) GetPeers(ctx context.Context, infoHash ID, v6 bool, onPeer func(netip.AddrPort)) []Node {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	cands := map[netip.AddrPort]*candidate{}
	addCand := func(a netip.AddrPort, id *ID) {
		if !a.IsValid() || a.Port() == 0 || a.Addr().Is6() != v6 || a.Addr().IsUnspecified() {
			return
		}
		c := cands[a]
		if c == nil {
			if len(cands) > 400 {
				return
			}
			c = &candidate{addr: a}
			cands[a] = c
		}
		if id != nil && !c.hasID {
			c.id, c.hasID = *id, true
		}
	}

	d.mu.Lock()
	for a, id := range d.known {
		id := id
		addCand(a, &id)
	}
	for _, a := range d.extra {
		addCand(a, nil)
	}
	d.mu.Unlock()
	for _, a := range d.resolveBootstrap(ctx, v6) {
		addCand(a, nil)
	}
	if len(cands) == 0 {
		return nil
	}

	type result struct {
		c    *candidate
		resp map[string]any
		err  error
	}
	results := make(chan result, alpha*2)
	inflight := 0

	sorted := func() []*candidate {
		list := make([]*candidate, 0, len(cands))
		for _, c := range cands {
			if !c.failed {
				list = append(list, c)
			}
		}
		sort.Slice(list, func(i, j int) bool {
			a, b := list[i], list[j]
			if a.hasID != b.hasID {
				return a.hasID
			}
			if !a.hasID {
				return false
			}
			return less(a.id.xor(infoHash), b.id.xor(infoHash))
		})
		return list
	}

	for {
		list := sorted()
		// Consider the closest kBucket candidates with IDs, plus ID-less
		// candidates while we know fewer than kBucket identified nodes.
		limit := kBucket
		withID := 0
		for _, c := range list {
			if c.hasID {
				withID++
			}
		}
		if withID < kBucket {
			limit = len(list)
		}
		for i := 0; i < len(list) && i < limit && inflight < alpha; i++ {
			c := list[i]
			if c.queried {
				continue
			}
			c.queried = true
			inflight++
			go func(c *candidate) {
				args := map[string]any{"info_hash": infoHash[:]}
				if v6 {
					args["want"] = []string{"n6"}
				} else {
					args["want"] = []string{"n4"}
				}
				r, err := d.query(ctx, c.addr, "get_peers", args)
				results <- result{c, r, err}
			}(c)
		}
		if inflight == 0 {
			break
		}
		var res result
		select {
		case res = <-results:
		case <-ctx.Done():
			res.err = ctx.Err()
		}
		if ctx.Err() != nil {
			break
		}
		inflight--
		if res.err != nil {
			res.c.failed = true
			continue
		}
		res.c.responded = true
		if idb := bytesGet(res.resp, "id"); len(idb) == 20 {
			var id ID
			copy(id[:], idb)
			res.c.id, res.c.hasID = id, true
		}
		res.c.token = bytesGet(res.resp, "token")
		for _, p := range parsePeers(listGet(res.resp, "values")) {
			if onPeer != nil {
				onPeer(p)
			}
		}
		for _, n := range parseNodes(bytesGet(res.resp, "nodes"), 26) {
			n := n
			addCand(n.Addr, &n.ID)
		}
		for _, n := range parseNodes(bytesGet(res.resp, "nodes6"), 38) {
			n := n
			addCand(n.Addr, &n.ID)
		}
	}

	var out []Node
	for _, c := range sorted() {
		if c.responded && c.hasID && len(c.token) > 0 {
			out = append(out, Node{Addr: c.addr, ID: c.id, Token: c.token})
			if len(out) == kBucket {
				break
			}
		}
	}
	return out
}

// Announce announces our presence for infoHash on the given nodes. The port
// is taken from the source port of the datagram (implied_port), which is the
// NAT mapping peers need for UDP hole punching.
func (d *DHT) Announce(ctx context.Context, infoHash ID, nodes []Node) int {
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for _, n := range nodes {
		wg.Add(1)
		go func(n Node) {
			defer wg.Done()
			args := map[string]any{
				"info_hash":    infoHash[:],
				"port":         6881,
				"implied_port": 1,
				"token":        n.Token,
			}
			if _, err := d.query(ctx, n.Addr, "announce_peer", args); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}(n)
	}
	wg.Wait()
	return ok
}

// Poll asks the given nodes directly for peers (no iteration) and returns
// fresh tokens for them.
func (d *DHT) Poll(ctx context.Context, infoHash ID, nodes []Node, onPeer func(netip.AddrPort)) []Node {
	var wg sync.WaitGroup
	var mu sync.Mutex
	var out []Node
	for _, n := range nodes {
		wg.Add(1)
		go func(n Node) {
			defer wg.Done()
			r, err := d.query(ctx, n.Addr, "get_peers", map[string]any{"info_hash": infoHash[:]})
			if err != nil {
				return
			}
			for _, p := range parsePeers(listGet(r, "values")) {
				if onPeer != nil {
					onPeer(p)
				}
			}
			if tok := bytesGet(r, "token"); len(tok) > 0 {
				n.Token = tok
			}
			mu.Lock()
			out = append(out, n)
			mu.Unlock()
		}(n)
	}
	wg.Wait()
	return out
}

func parseCompactAddr(b []byte) (netip.AddrPort, bool) {
	switch len(b) {
	case 6:
		ip := netip.AddrFrom4([4]byte(b[:4]))
		return netip.AddrPortFrom(ip, binary.BigEndian.Uint16(b[4:])), true
	case 18:
		ip := netip.AddrFrom16([16]byte(b[:16])).Unmap()
		return netip.AddrPortFrom(ip, binary.BigEndian.Uint16(b[16:])), true
	}
	return netip.AddrPort{}, false
}

func parsePeers(values []any) []netip.AddrPort {
	var out []netip.AddrPort
	for _, v := range values {
		b, ok := v.([]byte)
		if !ok {
			continue
		}
		if ap, ok := parseCompactAddr(b); ok && ap.Port() != 0 {
			out = append(out, ap)
		}
	}
	return out
}

type nodeInfo struct {
	ID   ID
	Addr netip.AddrPort
}

func parseNodes(b []byte, size int) []nodeInfo {
	var out []nodeInfo
	for len(b) >= size {
		var n nodeInfo
		copy(n.ID[:], b[:20])
		if ap, ok := parseCompactAddr(b[20:size]); ok {
			n.Addr = ap
			out = append(out, n)
		}
		b = b[size:]
	}
	return out
}

// CompactAddr encodes an address in compact peer format (used by tests).
func CompactAddr(a netip.AddrPort) []byte {
	ip := a.Addr()
	var b []byte
	if ip.Is4() {
		v := ip.As4()
		b = append(b, v[:]...)
	} else {
		v := ip.As16()
		b = append(b, v[:]...)
	}
	return binary.BigEndian.AppendUint16(b, a.Port())
}
