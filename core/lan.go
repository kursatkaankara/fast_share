package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"

	"golang.org/x/net/ipv4"
)

// Local network discovery.
//
// Each searching device periodically broadcasts a small datagram containing
// a tag derived from the pairing code, its random instance id and its TCP
// port. A device with the same tag replies by unicast and both dial each
// other over TCP; whichever authenticated connection the arbiter accepts
// first is used. Replies by unicast make discovery work even when a desktop
// firewall blocks inbound broadcasts (stateful firewalls allow the reply).
//
// Many Wi-Fi access points and phones drop broadcasts and multicasts
// between wireless clients, so from time to time the datagram is also sent
// by unicast to every address of the local subnet ("sweep").

const (
	lanMagic    = "FSL1"
	lanAnnounce = 1
	lanReply    = 2
	lanPktLen   = 4 + 1 + 16 + 16 + 2
)

var lanMulticast = netip.MustParseAddr("239.255.71.21")

type lanDiscovery struct {
	n      *Node
	listen *net.UDPConn // bound to the well known port (may be nil)
	send   *net.UDPConn // ephemeral port: sends announcements, receives replies
	mcSend *ipv4.PacketConn
	port   int

	mu sync.Mutex
}

func newLANDiscovery(n *Node) (*lanDiscovery, error) {
	l := &lanDiscovery{n: n, port: n.opts.LANPort}
	send, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		return nil, err
	}
	l.send = send
	l.mcSend = ipv4.NewPacketConn(send)
	_ = l.mcSend.SetMulticastTTL(1)
	_ = l.mcSend.SetMulticastLoopback(true)

	lc := net.ListenConfig{Control: reuseControl}
	pc, err := lc.ListenPacket(context.Background(), "udp4", net.JoinHostPort("0.0.0.0", strconv.Itoa(l.port)))
	if err != nil {
		n.logf("lan: cannot bind discovery port %d: %v (replies still work)", l.port, err)
	} else {
		l.listen = pc.(*net.UDPConn)
		p := ipv4.NewPacketConn(l.listen)
		joined := false
		if ifs, err := net.Interfaces(); err == nil {
			for i := range ifs {
				ifc := ifs[i]
				if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagMulticast == 0 {
					continue
				}
				if p.JoinGroup(&ifc, &net.UDPAddr{IP: lanMulticast.AsSlice()}) == nil {
					joined = true
				}
			}
		}
		if !joined {
			_ = p.JoinGroup(nil, &net.UDPAddr{IP: lanMulticast.AsSlice()})
		}
		go l.readLoop(l.listen)
	}
	go l.readLoop(l.send)
	return l, nil
}

func (l *lanDiscovery) close() {
	if l.listen != nil {
		l.listen.Close()
	}
	l.send.Close()
}

func (l *lanDiscovery) packet(typ byte, tag [16]byte) []byte {
	b := make([]byte, 0, lanPktLen)
	b = append(b, lanMagic...)
	b = append(b, typ)
	b = append(b, tag[:]...)
	b = append(b, l.n.instanceRaw[:]...)
	b = binary.BigEndian.AppendUint16(b, uint16(l.n.tcpPort))
	return b
}

// sendStats counts the results of the datagrams of one announce round.
type sendStats struct {
	ok     int // sent
	denied int // refused by the system ("no route to host", "not permitted")
}

func (st *sendStats) add(err error) {
	switch {
	case err == nil:
		st.ok++
	case errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.EPERM):
		st.denied++
	}
}

// maxSweep bounds the number of addresses of one sweep.
const maxSweep = 1024

// sweepTargets returns the host addresses of the private IPv4 subnets in
// prefixes (except own addresses). Subnets larger than a /24 are reduced to
// the /24 around the own address.
func sweepTargets(prefixes []netip.Prefix, port uint16) []netip.AddrPort {
	own := map[netip.Addr]bool{}
	for _, p := range prefixes {
		own[p.Addr()] = true
	}
	seen := map[netip.Addr]bool{}
	var out []netip.AddrPort
	for _, p := range prefixes {
		a := p.Addr()
		if !a.Is4() || !a.IsPrivate() || p.Bits() > 30 || p.Bits() < 8 {
			continue
		}
		if p.Bits() < 24 {
			p = netip.PrefixFrom(a, 24)
		}
		p = p.Masked()
		b := p.Addr().As4()
		first := binary.BigEndian.Uint32(b[:])
		last := first | uint32(0xffffffff)>>p.Bits()
		for v := first + 1; v < last; v++ { // skip network and broadcast
			var h [4]byte
			binary.BigEndian.PutUint32(h[:], v)
			ip := netip.AddrFrom4(h)
			if own[ip] || seen[ip] {
				continue
			}
			if len(out) >= maxSweep {
				return out
			}
			seen[ip] = true
			out = append(out, netip.AddrPortFrom(ip, port))
		}
	}
	return out
}

// announce sends one round of discovery datagrams; with sweep also by
// unicast to the addresses of the local subnets.
func (l *lanDiscovery) announce(s *search, sweep bool) sendStats {
	var st sendStats
	pkt := l.packet(lanAnnounce, s.keys.lanTag)
	port := uint16(l.port)
	targets := map[netip.AddrPort]bool{
		netip.AddrPortFrom(netip.AddrFrom4([4]byte{255, 255, 255, 255}), port): true,
	}
	prefixes := l.n.localPrefixes()
	for _, p := range prefixes {
		if !p.Addr().Is4() || p.Addr().IsLoopback() || p.Bits() >= 31 || p.Bits() < 8 {
			continue
		}
		a := p.Addr().As4()
		mask := uint32(0xffffffff) >> p.Bits()
		v := binary.BigEndian.Uint32(a[:]) | mask
		var bc [4]byte
		binary.BigEndian.PutUint32(bc[:], v)
		targets[netip.AddrPortFrom(netip.AddrFrom4(bc), port)] = true
	}
	for _, t := range l.n.opts.LANTargets {
		if ap, err := netip.ParseAddrPort(t); err == nil {
			targets[ap] = true
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for t := range targets {
		_, err := l.send.WriteToUDPAddrPort(pkt, t)
		st.add(err)
	}
	if sweep {
		for _, t := range sweepTargets(prefixes, port) {
			if !targets[t] {
				_, _ = l.send.WriteToUDPAddrPort(pkt, t)
			}
		}
	}
	// Multicast on every interface (some networks filter broadcasts).
	group := &net.UDPAddr{IP: lanMulticast.AsSlice(), Port: l.port}
	sent := false
	if ifs, err := net.Interfaces(); err == nil {
		for i := range ifs {
			ifc := ifs[i]
			if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagMulticast == 0 || ifc.Flags&net.FlagLoopback != 0 {
				continue
			}
			if l.mcSend.SetMulticastInterface(&ifc) == nil {
				_, err := l.mcSend.WriteTo(pkt, nil, group)
				st.add(err)
				if err == nil {
					sent = true
				}
			}
		}
	}
	if !sent {
		_, err := l.send.WriteToUDP(pkt, group)
		st.add(err)
	}
	return st
}

func (l *lanDiscovery) readLoop(c *net.UDPConn) {
	buf := make([]byte, 512)
	for {
		n, from, err := c.ReadFromUDPAddrPort(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		if n != lanPktLen || string(buf[:4]) != lanMagic {
			continue
		}
		l.handle(buf[:n], from)
	}
}

func (l *lanDiscovery) handle(pkt []byte, from netip.AddrPort) {
	typ := pkt[4]
	tag := pkt[5:21]
	inst := pkt[21:37]
	tcpPort := binary.BigEndian.Uint16(pkt[37:39])
	if bytes.Equal(inst, l.n.instanceRaw[:]) {
		return
	}
	s := l.n.currentSearch()
	if s == nil || s.bt || !s.isReady() || !bytes.Equal(tag, s.keys.lanTag[:]) {
		return
	}
	ip := from.Addr().Unmap()
	if typ == lanAnnounce {
		l.mu.Lock()
		_, _ = l.send.WriteToUDPAddrPort(l.packet(lanReply, s.keys.lanTag), from)
		l.mu.Unlock()
	}
	if tcpPort != 0 {
		l.n.dialTCP(s, netip.AddrPortFrom(ip, tcpPort))
	}
}

func (s *search) lanLoop() {
	start := time.Now()
	nextSweep := start.Add(2 * time.Second)
	deniedRounds := 0
	for s.ctx.Err() == nil {
		now := time.Now()
		sweep := s.wantSweep.Swap(false) || !now.Before(nextSweep)
		if sweep {
			if now.Sub(start) < 2*time.Minute {
				nextSweep = now.Add(10 * time.Second)
			} else {
				nextSweep = now.Add(30 * time.Second)
			}
		}
		// The sweep's own errors are not counted (unicast to addresses
		// without a device may fail), only broadcasts and multicasts.
		st := s.n.lan.announce(s, sweep)
		if st.ok == 0 && st.denied > 0 {
			if deniedRounds++; deniedRounds == 3 {
				s.n.localNetworkDenied(s)
			}
		} else {
			deniedRounds = 0
		}
		d := 700 * time.Millisecond
		switch el := time.Since(start); {
		case el > 2*time.Minute:
			d = 4 * time.Second
		case el > 15*time.Second:
			d = 2 * time.Second
		}
		if !s.sleep(d) {
			return
		}
	}
}

// localNetworkDenied is called when the system refuses every discovery
// datagram. On macOS 15 and later this means that the app has no "Local
// Network" permission (Privacy & Security), which blocks the local network
// entirely while the Internet still works.
func (n *Node) localNetworkDenied(s *search) {
	n.logf("lan: the system refuses local network datagrams")
	if runtime.GOOS != "darwin" {
		return
	}
	n.notice("error", "macOS, FastShare'in yerel ağa erişmesine izin vermiyor.")
	n.setDetail(s, macLocalNetworkHelp)
}

const macLocalNetworkHelp = "macOS yerel ağ erişimini engelliyor: Sistem Ayarları → Gizlilik ve Güvenlik → Yerel Ağ bölümünde FastShare'i açın, ardından FastShare'i kapatıp yeniden açın."
