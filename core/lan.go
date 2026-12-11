package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"strconv"
	"sync"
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

// announce sends one round of discovery datagrams.
func (l *lanDiscovery) announce(s *search) {
	pkt := l.packet(lanAnnounce, s.keys.lanTag)
	port := uint16(l.port)
	targets := map[netip.AddrPort]bool{
		netip.AddrPortFrom(netip.AddrFrom4([4]byte{255, 255, 255, 255}), port): true,
	}
	for _, p := range l.n.localPrefixes() {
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
		_, _ = l.send.WriteToUDPAddrPort(pkt, t)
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
				if _, err := l.mcSend.WriteTo(pkt, nil, group); err == nil {
					sent = true
				}
			}
		}
	}
	if !sent {
		_, _ = l.send.WriteToUDP(pkt, group)
	}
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
	if s == nil || !s.isReady() || !bytes.Equal(tag, s.keys.lanTag[:]) {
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
	for s.ctx.Err() == nil {
		s.n.lan.announce(s)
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
