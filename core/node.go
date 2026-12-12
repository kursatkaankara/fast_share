// Package core implements the FastShare engine that is shared by the desktop
// program and the Android app: pairing with a short code, peer discovery on
// the local network and over the Internet (via the BitTorrent DHT, without
// any server of our own) or over Bluetooth, authenticated encryption and
// file/text transfer.
package core

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/quic-go/quic-go"

	"github.com/kursatkaankara/fast_share/dht"
)

// DefaultLANPort is the UDP port used for local network discovery.
const DefaultLANPort = 47821

// Options configures a Node.
type Options struct {
	DeviceName string
	Platform   string // windows | macos | linux | android
	Version    string
	Sink       FileSink
	// OnEvent receives events from the engine's goroutines, in order for a
	// given state or transfer, sometimes while internal locks are held: it
	// must return quickly and must not call Node methods synchronously.
	OnEvent func(Event)
	// Internet enables rendezvous through the public BitTorrent DHT.
	Internet bool
	// Transport is TransportNetwork (default) or TransportBluetooth.
	Transport string
	// Bluetooth is the platform's Bluetooth LE layer (nil if there is none).
	Bluetooth BluetoothDriver
	// DataDir keeps the DHT node cache, the device id and the paired
	// devices between runs (optional).
	DataDir string
	// LANPort overrides the discovery port (tests).
	LANPort int
	// LANTargets are extra unicast discovery destinations (tests).
	LANTargets []string
	// DisableLAN turns off local network discovery (tests).
	DisableLAN bool
	// DHTBootstrap overrides the DHT bootstrap routers (tests).
	DHTBootstrap []string
	// Interfaces returns the local IPv4 prefixes. Needed on Android where
	// net.Interfaces is not permitted. Optional.
	Interfaces func() []netip.Prefix
	// Logf receives debug output (optional).
	Logf func(format string, args ...any)
}

// Node is a FastShare endpoint.
type Node struct {
	opts        Options
	instance    string
	instanceRaw [16]byte
	cert        tls.Certificate

	mu         sync.Mutex
	status     string
	code       string
	role       string
	detail     string
	reconnect  bool
	search     *search
	sess       *session
	deviceName string
	internet   bool
	closed     bool
	transport  string
	btState    string

	identity string // persistent device id
	paired   *pairedStore
	bt       BluetoothDriver
	btNotify chan struct{}
	btQuit   chan struct{}
	btDone   chan struct{}

	tcpLn   net.Listener
	tcpPort int
	udp     *net.UDPConn
	qt      *quic.Transport
	qln     *quic.Listener
	dht     *dht.DHT
	lan     *lanDiscovery

	// emitMu serialises state events: without it a state computed before a
	// change could be delivered after the event of that change, leaving the
	// UI on a stale screen (e.g. "searching" while connected).
	emitMu sync.Mutex

	tidCounter  atomic.Uint32
	textCounter atomic.Uint32
	sessCounter atomic.Uint32
}

// NewNode creates a node and opens its sockets.
func NewNode(opts Options) (*Node, error) {
	if opts.Sink == nil {
		return nil, errors.New("core: Sink is required")
	}
	if opts.LANPort == 0 {
		opts.LANPort = DefaultLANPort
	}
	if opts.OnEvent == nil {
		opts.OnEvent = func(Event) {}
	}
	n := &Node{
		opts:       opts,
		status:     StatusIdle,
		deviceName: cleanDeviceName(opts.DeviceName),
		internet:   opts.Internet,
		transport:  TransportNetwork,
		identity:   loadDeviceID(opts.DataDir),
	}
	n.paired = loadPaired(opts.DataDir, n.logf)
	if n.deviceName == "" {
		n.deviceName = "FastShare"
	}
	_, _ = rand.Read(n.instanceRaw[:])
	n.instance = hex.EncodeToString(n.instanceRaw[:])
	cert, err := selfSignedCert()
	if err != nil {
		return nil, err
	}
	n.cert = cert

	// TCP listener for direct connections on the local network.
	if ln, err := net.Listen("tcp", ":0"); err == nil {
		n.tcpLn = ln
		n.tcpPort = ln.Addr().(*net.TCPAddr).Port
		go n.acceptTCP()
	} else {
		n.logf("tcp listen: %v", err)
	}

	// One UDP socket shared by QUIC and the DHT.
	if err := n.setupUDP(); err != nil {
		n.logf("udp setup: %v", err)
	}

	if !opts.DisableLAN {
		if l, err := newLANDiscovery(n); err == nil {
			n.lan = l
		} else {
			n.logf("lan discovery: %v", err)
		}
	}

	if opts.Bluetooth != nil {
		n.bt = opts.Bluetooth
		n.btNotify = make(chan struct{}, 1)
		n.btQuit = make(chan struct{})
		n.btDone = make(chan struct{})
		go n.btLoop()
	}
	if opts.Transport == TransportBluetooth {
		n.mu.Lock()
		n.transport = TransportBluetooth
		var s *search
		if n.bt != nil {
			s = n.btStartLocked()
		}
		n.mu.Unlock()
		if s != nil {
			go s.runBT()
		}
	}
	return n, nil
}

func (n *Node) logf(format string, args ...any) {
	if n.opts.Logf != nil {
		n.opts.Logf(format, args...)
	}
}

func (n *Node) setupUDP() error {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{})
	if err != nil {
		conn, err = net.ListenUDP("udp4", &net.UDPAddr{})
		if err != nil {
			return err
		}
	}
	_ = conn.SetReadBuffer(4 << 20)
	_ = conn.SetWriteBuffer(4 << 20)
	n.udp = conn
	n.dht = dht.New(dht.Config{
		Bootstrap: n.opts.DHTBootstrap,
		Send: func(b []byte, to netip.AddrPort) error {
			_, err := conn.WriteToUDPAddrPort(b, to)
			return err
		},
		Resolve: resolveHost,
	})
	n.dht.AddNodes(n.loadDHTCache())
	demux := &demuxConn{c: conn, onDHT: n.dht.HandlePacket}
	n.qt = &quic.Transport{Conn: demux}
	ln, err := n.qt.Listen(serverTLS(n.cert), quicConfig())
	if err != nil {
		return err
	}
	n.qln = ln
	go n.acceptQUIC()
	return nil
}

// resolveHost resolves with the system resolver and falls back to public DNS
// servers (useful where the platform resolver is unavailable to Go).
func resolveHost(ctx context.Context, host string) ([]netip.Addr, error) {
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err == nil && len(ips) > 0 {
		return ips, nil
	}
	r := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			for _, s := range []string{"1.1.1.1:53", "8.8.8.8:53", "9.9.9.9:53"} {
				if c, err := d.DialContext(ctx, "udp", s); err == nil {
					return c, nil
				}
			}
			return nil, errors.New("dns unavailable")
		},
	}
	return r.LookupNetIP(ctx, "ip", host)
}

func (n *Node) dhtCachePath() string {
	if n.opts.DataDir == "" {
		return ""
	}
	return filepath.Join(n.opts.DataDir, "dht-nodes.txt")
}

func (n *Node) loadDHTCache() []netip.AddrPort {
	p := n.dhtCachePath()
	if p == "" {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var out []netip.AddrPort
	for _, line := range strings.Split(string(b), "\n") {
		if ap, err := netip.ParseAddrPort(strings.TrimSpace(line)); err == nil {
			out = append(out, ap)
		}
		if len(out) >= 200 {
			break
		}
	}
	return out
}

func (n *Node) saveDHTCache() {
	p := n.dhtCachePath()
	if p == "" || n.dht == nil {
		return
	}
	nodes := n.dht.KnownNodes()
	if len(nodes) < 8 {
		return
	}
	var b strings.Builder
	for i, a := range nodes {
		if i >= 200 {
			break
		}
		b.WriteString(a.String())
		b.WriteByte('\n')
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte(b.String()), 0o644)
}

func (n *Node) myInfo() PeerInfo {
	n.mu.Lock()
	defer n.mu.Unlock()
	return PeerInfo{
		Instance: n.instance,
		Device:   n.identity,
		Name:     n.deviceName,
		Platform: n.opts.Platform,
		Version:  n.opts.Version,
		Proto:    ProtocolVersion,
	}
}

// ---- public API ----------------------------------------------------------

// GenerateCode creates a new pairing code and starts waiting for the peer.
func (n *Node) GenerateCode() (string, error) {
	code := GenerateCode()
	if err := n.startSearch(code, "host"); err != nil {
		return "", err
	}
	return code, nil
}

// Join starts looking for the peer that created code.
func (n *Node) Join(code string) error {
	c, err := NormalizeCode(code)
	if err != nil {
		return err
	}
	return n.startSearch(c, "join")
}

// Stop cancels the search or closes the connection. In Bluetooth mode the
// node then waits for its paired devices without looking for them, so it
// stays reachable but does not reconnect by itself.
func (n *Node) Stop() {
	n.mu.Lock()
	s, sess := n.search, n.sess
	n.search, n.sess = nil, nil
	n.status, n.code, n.role, n.detail, n.reconnect = StatusIdle, "", "", "", false
	var idle *search
	if n.transport == TransportBluetooth && n.bt != nil && !n.closed {
		idle = n.newBTSearchLocked("", true)
	}
	n.mu.Unlock()
	if s != nil {
		s.cancelExcept(nil)
	}
	if sess != nil {
		sess.closeLocal()
	}
	if idle != nil {
		go idle.runBT()
	}
	n.emitState()
}

// Close stops everything and releases the sockets.
func (n *Node) Close() {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return
	}
	n.closed = true
	n.mu.Unlock()
	n.Stop()
	if n.bt != nil {
		close(n.btQuit)
		select {
		case <-n.btDone:
		case <-time.After(3 * time.Second):
		}
	}
	n.saveDHTCache()
	if n.tcpLn != nil {
		n.tcpLn.Close()
	}
	if n.lan != nil {
		n.lan.close()
	}
	if n.qln != nil {
		n.qln.Close()
	}
	if n.qt != nil {
		n.qt.Close()
	}
	if n.udp != nil {
		n.udp.Close()
	}
}

// SetDeviceName changes the name shown to peers.
func (n *Node) SetDeviceName(name string) {
	name = cleanDeviceName(name)
	if name == "" {
		return
	}
	n.mu.Lock()
	n.deviceName = name
	sess := n.sess
	n.mu.Unlock()
	if sess != nil {
		sess.sendInfoUpdate()
	}
	n.emitState()
}

// maxDeviceName is the maximum length of a device name in bytes.
const maxDeviceName = 64

// cleanDeviceName trims a device name and shortens it to maxDeviceName
// bytes without cutting a multi-byte character in half (which would show up
// as "\ufffd" on the other side, e.g. with Turkish letters).
func cleanDeviceName(name string) string {
	name = strings.TrimSpace(strings.ToValidUTF8(name, ""))
	for len(name) > maxDeviceName {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return strings.TrimSpace(name)
}

// SetInternet enables or disables Internet (DHT) rendezvous for new searches.
func (n *Node) SetInternet(on bool) {
	n.mu.Lock()
	n.internet = on
	n.mu.Unlock()
	n.emitState()
}

// State returns the current state.
func (n *Node) State() StateInfo {
	n.mu.Lock()
	defer n.mu.Unlock()
	st := StateInfo{
		Status:       n.status,
		Code:         n.code,
		Role:         n.role,
		Detail:       n.detail,
		Reconnecting: n.reconnect,
		DeviceName:   n.deviceName,
		Internet:     n.internet,
		Transport:    n.transport,
		BTSupported:  n.bt != nil,
		Paired:       n.paired.infos(),
	}
	if n.transport == TransportBluetooth {
		switch {
		case n.bt == nil:
			st.Bluetooth = BTUnsupported
		case n.btState == "":
			st.Bluetooth = BTStarting
		default:
			st.Bluetooth = n.btState
		}
	}
	if n.sess != nil {
		p := n.sess.peerInfo()
		st.Peer = &p
		st.Via = n.sess.raw.via()
		st.Remote = n.sess.raw.remote()
	}
	return st
}

// SendText sends a text message to the connected peer.
func (n *Node) SendText(text string) error {
	s := n.currentSession()
	if s == nil {
		return errNotConnected
	}
	return s.sendText(text)
}

// SendFile streams a file to the peer. It blocks until the receiver has
// confirmed the file (or the transfer failed). size may be -1 if unknown.
// Cancelling ctx cancels the transfer.
func (n *Node) SendFile(ctx context.Context, name, relPath string, size int64, r io.Reader) error {
	s := n.currentSession()
	if s == nil {
		return errNotConnected
	}
	return s.sendFile(ctx, name, relPath, size, r)
}

// CancelTransfer cancels a running transfer by id.
func (n *Node) CancelTransfer(id string) {
	if s := n.currentSession(); s != nil {
		s.cancelTransfer(id)
	}
}

var errNotConnected = errors.New("bağlı bir cihaz yok")

func (n *Node) currentSession() *session {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.sess
}

func (n *Node) currentSearch() *search {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.search
}

// ---- events ----------------------------------------------------------------

func (n *Node) emit(ev Event) { n.opts.OnEvent(ev) }

func (n *Node) emitState() {
	n.emitMu.Lock()
	defer n.emitMu.Unlock()
	st := n.State()
	n.emit(Event{Type: "state", State: &st})
	n.btKick()
}

func (n *Node) notice(level, msg string) {
	n.emit(Event{Type: "notice", Notice: &NoticeInfo{Level: level, Message: msg}})
}

func (n *Node) setDetail(s *search, detail string) {
	n.mu.Lock()
	if n.search != s || s.passive || n.detail == detail {
		n.mu.Unlock()
		return
	}
	n.detail = detail
	n.mu.Unlock()
	n.emitState()
}

// ---- search & connection establishment -----------------------------------

type search struct {
	n      *Node
	code   string
	keys   codeKeys
	ready  chan struct{}
	ctx    context.Context
	cancel context.CancelFunc
	chosen atomic.Bool
	found  atomic.Int32
	// failures counts authentication attempts with a wrong code.
	failures atomic.Int32
	// sameNet is set when the DHT shows the peer behind our own public
	// address, i.e. on the same network (or the same carrier NAT).
	sameNet atomic.Bool
	// wantSweep asks the LAN loop for a subnet sweep right away.
	wantSweep atomic.Bool
	// bt marks a Bluetooth search; passive ones only wait for paired
	// devices (the node shows as idle).
	bt, passive bool
	bts         btTries

	mu       sync.Mutex
	inflight map[string]time.Time
	conns    map[rawConn]bool
}

func (n *Node) startSearch(code, role string) error {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return errors.New("kapalı")
	}
	bt := n.transport == TransportBluetooth
	if bt && n.bt == nil {
		n.mu.Unlock()
		return errBTUnsupported
	}
	old, oldSess := n.search, n.sess
	n.search, n.sess = nil, nil
	s := n.newSearchLocked(code)
	s.bt = bt
	n.status, n.code, n.role, n.reconnect = StatusSearching, code, role, false
	n.detail = "Hazırlanıyor…"
	if bt {
		n.detail = n.btDetailLocked(s)
	}
	internet := n.internet
	n.mu.Unlock()
	if old != nil {
		old.cancelExcept(nil)
	}
	if oldSess != nil {
		oldSess.closeLocal()
	}
	n.emitState()
	if bt {
		go s.runBT()
	} else {
		go s.run(nil, internet)
	}
	return nil
}

func (n *Node) newSearchLocked(code string) *search {
	ctx, cancel := context.WithCancel(context.Background())
	s := &search{
		n: n, code: code, ready: make(chan struct{}),
		ctx: ctx, cancel: cancel,
		inflight: map[string]time.Time{},
		conns:    map[rawConn]bool{},
	}
	n.search = s
	return s
}

func (s *search) run(keys *codeKeys, internet bool) {
	if keys != nil {
		s.keys = *keys
	} else {
		s.keys = deriveKeys(s.code)
	}
	close(s.ready)
	if s.ctx.Err() != nil {
		return
	}
	n := s.n
	if internet && n.dht != nil {
		n.setDetail(s, "Yerel ağda ve internette aranıyor…")
		go s.dhtLoop(false)
		go s.dhtLoop(true)
	} else {
		n.setDetail(s, "Yerel ağda aranıyor…")
	}
	if n.lan != nil {
		go s.lanLoop()
	}
}

func (s *search) isReady() bool {
	select {
	case <-s.ready:
		return true
	default:
		return false
	}
}

func (s *search) sleep(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-s.ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// begin marks a dial to key as in progress; it returns false if a dial to the
// same destination is already running or happened very recently.
func (s *search) begin(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return false
	}
	if t, ok := s.inflight[key]; ok && (t.IsZero() || time.Since(t) < 3*time.Second) {
		return false
	}
	s.inflight[key] = time.Time{}
	return true
}

func (s *search) end(key string) {
	s.mu.Lock()
	s.inflight[key] = time.Now()
	s.mu.Unlock()
}

func (s *search) track(c rawConn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return false
	}
	s.conns[c] = true
	return true
}

func (s *search) untrack(c rawConn) {
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
}

// cancelExcept stops the search and closes every pending connection but keep.
func (s *search) cancelExcept(keep rawConn) {
	s.cancel()
	s.mu.Lock()
	var toClose []rawConn
	for c := range s.conns {
		if c != keep {
			toClose = append(toClose, c)
		}
	}
	s.conns = map[rawConn]bool{}
	s.mu.Unlock()
	for _, c := range toClose {
		c.Close()
	}
}

// handleRaw authenticates a new network connection with the pairing code
// and, if it wins the race, turns it into the session.
func (n *Node) handleRaw(s *search, raw rawConn) {
	n.handleAuthed(s, raw, func() (PeerInfo, error) {
		return authenticate(raw, s.keys.code, n.myInfo())
	}, nil)
}

// handleAuthed authenticates a connection with auth and, if it wins the
// race, turns it into the session. When several connections succeed at the
// same time (both peers dial each other, LAN and Internet in parallel), the
// peer with the larger instance id acts as arbiter and accepts exactly one
// of them. chosen (optional) runs once both sides agreed on the connection,
// before the session starts.
func (n *Node) handleAuthed(s *search, raw rawConn, auth func() (PeerInfo, error), chosen func(PeerInfo)) {
	if !s.track(raw) {
		raw.Close()
		return
	}
	defer s.untrack(raw)
	select {
	case <-s.ready:
	case <-s.ctx.Done():
		raw.Close()
		return
	}
	n.setDetail(s, "Cihaz bulundu, şifreli doğrulama yapılıyor…")
	peer, err := auth()
	if err != nil {
		n.logf("authenticate %s: %v", raw.remote(), err)
		raw.Close()
		// Only attempts at the pairing code count as guesses; a paired
		// device authenticates with a long random secret.
		if wrong := errors.Is(err, errWrongCode); s.code != "" && (wrong || errors.Is(err, errPakeUnconfirmed)) {
			n.authFailed(s, wrong)
		}
		return
	}
	if n.instance > peer.Instance {
		if s.ctx.Err() != nil || !s.chosen.CompareAndSwap(false, true) {
			_ = raw.SetWriteDeadline(time.Now().Add(2 * time.Second))
			_ = writeFrame(raw, frDecision, []byte{0})
			raw.Close()
			return
		}
		_ = raw.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if err := writeFrame(raw, frDecision, []byte{1}); err != nil {
			s.chosen.Store(false)
			raw.Close()
			return
		}
		_ = raw.SetWriteDeadline(time.Time{})
	} else {
		_ = raw.SetReadDeadline(time.Now().Add(10 * time.Second))
		p, err := expectFrame(raw, frDecision)
		_ = raw.SetReadDeadline(time.Time{})
		if err != nil || len(p) != 1 || p[0] != 1 {
			raw.Close()
			return
		}
		if !s.chosen.CompareAndSwap(false, true) {
			raw.Close()
			return
		}
	}
	if s.ctx.Err() != nil {
		raw.Close()
		return
	}
	if chosen != nil {
		chosen(peer)
	}
	if !n.establish(s, raw, peer) {
		raw.Close()
	}
}

// maxAuthFailures is the number of wrong-code attempts after which a search
// is stopped. Each attempt lets an attacker test one guess of the 6 digit
// code (the PAKE prevents offline guessing), so without a limit the code
// could be found by trying all of them while we wait for the peer. A real
// peer with a different code never gets this far: it cannot even find us,
// because discovery uses values derived from the code.
const maxAuthFailures = 10

func (n *Node) authFailed(s *search, wrongCode bool) {
	if s.ctx.Err() != nil {
		return
	}
	if s.failures.Add(1) < maxAuthFailures {
		if wrongCode {
			n.notice("warn", "Bir cihaz bağlanmayı denedi ancak kod doğrulanamadı.")
		}
		return
	}
	n.mu.Lock()
	if n.search != s {
		n.mu.Unlock()
		return
	}
	n.search = nil
	n.status, n.code, n.role, n.detail, n.reconnect = StatusIdle, "", "", "", false
	n.mu.Unlock()
	s.cancelExcept(nil)
	n.logf("too many failed authentications, search stopped")
	n.notice("error", "Bu kodla çok sayıda hatalı bağlanma denemesi yapıldı; güvenlik için eşleşme durduruldu. Yeni bir kod oluşturun.")
	n.emitState()
}

func (n *Node) establish(s *search, raw rawConn, peer PeerInfo) bool {
	n.mu.Lock()
	if n.search != s || n.sess != nil {
		n.mu.Unlock()
		return false
	}
	n.search = nil
	sess := newSession(n, raw, peer, s)
	n.sess = sess
	n.status, n.detail, n.reconnect = StatusConnected, "", false
	n.mu.Unlock()
	s.cancelExcept(raw)
	n.logf("connected to %s (%s) via %s %s", peer.Name, peer.Platform, raw.via(), raw.remote())
	n.emitState()
	go sess.run()
	return true
}

type endReason int

const (
	endLocal endReason = iota
	endPeerBye
	endError
)

func (n *Node) onSessionEnd(sess *session, reason endReason, err error) {
	n.mu.Lock()
	if n.sess != sess {
		n.mu.Unlock()
		return
	}
	n.sess = nil
	if sess.search.bt {
		n.btSessionEndLocked(reason, err)
		return
	}
	if reason == endError && !n.closed {
		// Connection lost: look for the peer again with the same code.
		s := n.newSearchLocked(sess.search.code)
		n.status, n.reconnect = StatusSearching, true
		n.detail = "Bağlantı koptu, yeniden bağlanılıyor…"
		internet := n.internet
		keys := sess.search.keys
		n.mu.Unlock()
		n.logf("session lost: %v", err)
		n.emitState()
		go s.run(&keys, internet)
		return
	}
	n.status, n.code, n.role, n.detail, n.reconnect = StatusIdle, "", "", "", false
	n.mu.Unlock()
	if reason == endPeerBye {
		n.notice("info", "Karşı cihaz bağlantıyı kapattı.")
	}
	n.emitState()
}

// ---- TCP (local network) ---------------------------------------------------

func (n *Node) acceptTCP() {
	for {
		c, err := n.tcpLn.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			s := n.currentSearch()
			if s == nil || s.bt {
				c.Close()
				return
			}
			tc := tls.Server(c, serverTLS(n.cert))
			ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
			defer cancel()
			if err := tc.HandshakeContext(ctx); err != nil {
				c.Close()
				return
			}
			n.handleRaw(s, &tlsRaw{Conn: tc, isInit: false})
		}(c)
	}
}

func (n *Node) dialTCP(s *search, addr netip.AddrPort) {
	key := "tcp:" + addr.String()
	if !s.begin(key) {
		return
	}
	go func() {
		defer s.end(key)
		ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
		defer cancel()
		d := net.Dialer{Timeout: 5 * time.Second}
		c, err := d.DialContext(ctx, "tcp", addr.String())
		if err != nil {
			return
		}
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
		tc := tls.Client(c, clientTLS())
		if err := tc.HandshakeContext(ctx); err != nil {
			c.Close()
			return
		}
		n.handleRaw(s, &tlsRaw{Conn: tc, isInit: true})
	}()
}

// ---- QUIC (Internet) -------------------------------------------------------

func (n *Node) acceptQUIC() {
	for {
		qc, err := n.qln.Accept(context.Background())
		if err != nil {
			return
		}
		go func(qc *quic.Conn) {
			s := n.currentSearch()
			if s == nil || s.bt {
				_ = qc.CloseWithError(1, "busy")
				return
			}
			ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
			defer cancel()
			raw, err := acceptQUICStream(ctx, qc)
			if err != nil {
				_ = qc.CloseWithError(1, "no stream")
				return
			}
			n.handleRaw(s, raw)
		}(qc)
	}
}

// dialQUIC punches a hole towards addr and dials it over QUIC.
func (n *Node) dialQUIC(s *search, addr netip.AddrPort) {
	key := "quic:" + addr.String()
	if !s.begin(key) {
		return
	}
	go func() {
		for i := 0; i < 40; i++ {
			if _, err := n.udp.WriteToUDPAddrPort(punchPacket, addr); err != nil {
				return
			}
			if !s.sleep(250 * time.Millisecond) {
				return
			}
		}
	}()
	go func() {
		defer s.end(key)
		// The dial context must not outlive the handshake: cancelling it
		// later would not matter, but we only want to abort while dialing.
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		stop := context.AfterFunc(s.ctx, cancel)
		defer stop()
		qc, err := n.qt.Dial(ctx, net.UDPAddrFromAddrPort(addr), clientTLS(), quicConfig())
		if err != nil {
			return
		}
		raw, err := openQUICStream(ctx, qc)
		if err != nil {
			_ = qc.CloseWithError(1, "stream")
			return
		}
		n.handleRaw(s, raw)
	}()
}

func (s *search) dhtLoop(v6 bool) {
	n := s.n
	d := n.dht
	ih := dht.ID(s.keys.infoHash)
	onPeer := func(p netip.AddrPort) {
		if s.ctx.Err() != nil {
			return
		}
		sameNAT := false
		for _, own := range d.ExternalAddrs() {
			if own == p {
				return
			}
			if own.Addr() == p.Addr() {
				sameNAT = true
			}
		}
		first := s.found.Add(1) == 1
		if sameNAT && !s.sameNet.Swap(true) {
			// The peer has our public address, so it is behind the same
			// router. Reaching it through that address needs NAT
			// hairpinning, which most home routers lack: the connection has
			// to be made on the local network.
			s.wantSweep.Store(true)
			n.setDetail(s, "Diğer cihaz aynı ağda görünüyor, yerel ağ üzerinden bağlanılıyor…")
			go s.hint(15*time.Second, sameNetworkHelp)
		} else if first && !s.sameNet.Load() {
			n.setDetail(s, "İnternette bir cihaz bulundu, bağlanılıyor…")
			go s.hint(30*time.Second, internetHelp)
		}
		n.dialQUIC(s, p)
	}
	for s.ctx.Err() == nil {
		nodes := d.GetPeers(s.ctx, ih, v6, onPeer)
		if s.ctx.Err() != nil {
			return
		}
		if len(nodes) == 0 {
			if !v6 {
				n.logf("dht: no nodes reachable")
			}
			if !s.sleep(10 * time.Second) {
				return
			}
			continue
		}
		d.Announce(s.ctx, ih, nodes)
		if !v6 && s.found.Load() == 0 {
			n.setDetail(s, fmt.Sprintf("Yerel ağda ve internette (DHT, %d düğüm) aranıyor…", len(nodes)))
		}
		for i := 0; i < 20; i++ {
			if !s.sleep(3 * time.Second) {
				return
			}
			if fresh := d.Poll(s.ctx, ih, nodes, onPeer); len(fresh) > 0 {
				nodes = fresh
			}
			if i%5 == 4 {
				d.Announce(s.ctx, ih, nodes)
			}
		}
	}
}

const sameNetworkHelp = "Diğer cihaz aynı ağda görünüyor ancak ona yerel ağ üzerinden ulaşılamıyor. " +
	"Mac kullanıyorsanız Sistem Ayarları → Gizlilik ve Güvenlik → Yerel Ağ bölümünde FastShare'i açıp programı yeniden başlatın. " +
	"İki cihazın da aynı Wi-Fi'a bağlı olduğundan (misafir ağı değil) ve VPN'in kapalı olduğundan emin olun."

const internetHelp = "Diğer cihaz internette bulundu ancak doğrudan bağlantı kurulamıyor; ağlardan biri (ör. bazı mobil operatörler, kurum ağları) buna izin vermiyor olabilir. " +
	"Cihazları aynı Wi-Fi'a bağlamayı ya da telefonun erişim noktasını kullanmayı deneyin."

// hint shows help on the searching screen if no connection was made within
// d. An internet hint is skipped once the peer turned out to be on the same
// network.
func (s *search) hint(d time.Duration, msg string) {
	if !s.sleep(d) {
		return
	}
	if msg == internetHelp && s.sameNet.Load() {
		return
	}
	s.n.setDetail(s, msg)
}

// ---- helpers ---------------------------------------------------------------

func (n *Node) localPrefixes() []netip.Prefix {
	if n.opts.Interfaces != nil {
		return n.opts.Interfaces()
	}
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []netip.Prefix
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(ipn.IP)
			if !ok {
				continue
			}
			ip = ip.Unmap()
			if !ip.Is4() {
				continue
			}
			ones, _ := ipn.Mask.Size()
			out = append(out, netip.PrefixFrom(ip, ones))
		}
	}
	return out
}

func init() {
	// quic-go prints a warning when it cannot enlarge UDP buffers; that is
	// harmless for us and only confuses users of the console window.
	_ = os.Setenv("QUIC_GO_DISABLE_RECEIVE_BUFFER_WARNING", "true")
	log.SetFlags(log.Ltime)
}
