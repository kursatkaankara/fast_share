package core

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

// Bluetooth mode.
//
// In Bluetooth mode the devices talk over Bluetooth Low Energy instead of
// the network, so no Wi-Fi or Internet access is needed. Two devices are
// paired once with a code, exactly like on the network; the pairing then
// leaves a shared secret on both devices, and from then on they find and
// authenticate each other automatically.
//
// The platform's Bluetooth layer (BluetoothDriver) only moves bytes: it
// advertises a small discovery payload, reads the payload of nearby
// devices and opens L2CAP channels. Over such a channel the engine runs the
// same protocol as on the network: TLS 1.3, then CPace bound to the TLS
// session, then the session frames. The password of the PAKE is the code
// when pairing and the stored secret afterwards.

// Transport modes.
const (
	TransportNetwork   = "network"
	TransportBluetooth = "bluetooth"
)

// Bluetooth adapter states (StateInfo.Bluetooth).
const (
	BTUnsupported  = "unsupported"  // no Bluetooth LE support (or no driver on this platform)
	BTStarting     = "starting"     // the driver is starting / asking for permission
	BTOff          = "off"          // Bluetooth is turned off
	BTUnauthorized = "unauthorized" // the app is not allowed to use Bluetooth
	BTOn           = "on"
)

// Bluetooth LE identifiers shared by all platforms.
const (
	BTServiceUUID = "7b47f33b-e564-44b2-aff7-cfad8e915b9e"
	BTInfoUUID    = "7b47f33c-e564-44b2-aff7-cfad8e915b9e"
)

// BluetoothDriver is the platform's Bluetooth Low Energy layer.
//
// While advertising (Update with a non-nil payload) the driver acts as a
// peripheral: it advertises BTServiceUUID and serves a GATT service of that
// UUID with one readable characteristic, BTInfoUUID, whose value is the PSM
// of an L2CAP channel it listens on (2 bytes, big endian) followed by the
// payload. Every incoming L2CAP connection is passed to BluetoothConn with
// initiator false.
//
// While scanning, the driver acts as a central: for each device that
// advertises the service it reads the characteristic (at most every few
// seconds per device), passes the bytes after the PSM to BluetoothPeer and,
// if that returns true, opens an L2CAP channel to the PSM and passes it to
// BluetoothConn with initiator true.
//
// Start, Update and Stop are called from a single goroutine. They must
// return quickly and must not call the host synchronously.
type BluetoothDriver interface {
	Start(host BluetoothHost)
	Update(advertise []byte, scan bool)
	Stop()
}

// BluetoothHost receives the callbacks of a BluetoothDriver. *Node
// implements it.
type BluetoothHost interface {
	// BluetoothState reports the adapter state (BTOn, BTOff, ...).
	BluetoothState(state string)
	// BluetoothPeer is called with the discovery payload of a nearby
	// device and reports whether the driver should connect to it.
	BluetoothPeer(info []byte) bool
	// BluetoothConn hands over an open L2CAP channel.
	BluetoothConn(c net.Conn, initiator bool, remote string)
}

var (
	errBTUnsupported = errors.New("Bluetooth bu cihazda desteklenmiyor")
	errBTNotSelected = errors.New("Bluetooth modu seçili değil")
	errNoPaired      = errors.New("eşleşmiş cihaz yok; önce bir kodla eşleştirin")
	errBTRejected    = errors.New("karşı cihaz bağlantıyı reddetti")
)

// btActiveSearch is how long the engine looks for paired devices before
// it waits passively (still reachable for the other device).
var btActiveSearch = 3 * time.Minute

// btDialDelay: when both devices scan, the one with the smaller instance id
// waits this long for the other to connect before connecting itself (so
// that usually only one channel is opened).
var btDialDelay = 8 * time.Second

// btRetry is the minimum time between two connection attempts to the same
// device.
var btRetry = 20 * time.Second

// btChunkSize is the size of file data frames over Bluetooth: smaller than
// on the network so that progress and keepalives are not held up for long
// on a slow link.
const btChunkSize = 32 << 10

const btPairLabel = "EXPORTER-fastshare-bt-pairing"

// ---- discovery payload -------------------------------------------------------

const (
	btInfoVersion  = 1
	btFlagPairing  = 1 << 0 // waiting for a device with the same code
	btFlagScanning = 1 << 1 // connects to others by itself
	btFlagPaired   = 1 << 2 // accepts paired devices
	btTagLen       = 8
	btAdvTokenLen  = 4
	btHelloTagLen  = 16
)

// btInfo is the discovery payload:
//
//	version (1) | instance (16) | flags (1) | [tag (8) if pairing] |
//	count (1) | count × token (4)
//
// The tag is derived from the pairing code (like on the local network). A
// token is HMAC(secret, instance) of one paired device: a device recognises
// its partners without the payload revealing who they are, and since the
// instance id changes every time the program starts, the tokens cannot be
// used to follow a device around.
type btInfo struct {
	instance [16]byte
	flags    byte
	tag      []byte
	tokens   [][]byte
}

func encodeBTInfo(i btInfo) []byte {
	b := make([]byte, 0, 19+btTagLen+len(i.tokens)*btAdvTokenLen)
	b = append(b, btInfoVersion)
	b = append(b, i.instance[:]...)
	b = append(b, i.flags)
	if i.flags&btFlagPairing != 0 {
		b = append(b, i.tag[:btTagLen]...)
	}
	b = append(b, byte(len(i.tokens)))
	for _, t := range i.tokens {
		b = append(b, t[:btAdvTokenLen]...)
	}
	return b
}

func parseBTInfo(b []byte) (btInfo, bool) {
	var i btInfo
	if len(b) < 19 || b[0] != btInfoVersion {
		return i, false
	}
	copy(i.instance[:], b[1:17])
	i.flags = b[17]
	b = b[18:]
	if i.flags&btFlagPairing != 0 {
		if len(b) < btTagLen {
			return i, false
		}
		i.tag, b = b[:btTagLen], b[btTagLen:]
	}
	if len(b) < 1 {
		return i, false
	}
	cnt := int(b[0])
	b = b[1:]
	if len(b) < cnt*btAdvTokenLen {
		return i, false
	}
	for k := 0; k < cnt; k++ {
		i.tokens = append(i.tokens, b[k*btAdvTokenLen:(k+1)*btAdvTokenLen])
	}
	return i, true
}

func btMAC(secret []byte, label string, data []byte, n int) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(label))
	m.Write(data)
	return m.Sum(nil)[:n]
}

func advToken(secret, instance []byte) []byte {
	return btMAC(secret, "fastshare/bt/adv|", instance, btAdvTokenLen)
}

func helloToken(secret, ekm []byte) []byte {
	return btMAC(secret, "fastshare/bt/hello|", ekm, btHelloTagLen)
}

// ---- driver configuration ------------------------------------------------------

type btWant struct {
	enabled bool
	adv     []byte
	scan    bool
}

// btWantLocked computes what the driver should do in the current state.
func (n *Node) btWantLocked() btWant {
	w := btWant{enabled: n.transport == TransportBluetooth && n.bt != nil && !n.closed}
	if !w.enabled || n.sess != nil {
		return w
	}
	s := n.search
	if s == nil || !s.bt || !s.isReady() || s.ctx.Err() != nil {
		return w
	}
	info := btInfo{instance: n.instanceRaw}
	if s.code != "" {
		info.flags = btFlagPairing | btFlagScanning
		info.tag = s.keys.lanTag[:btTagLen]
		w.scan = true
	} else {
		devs := n.paired.snapshot()
		if len(devs) == 0 {
			return w
		}
		info.flags = btFlagPaired
		if !s.passive {
			info.flags |= btFlagScanning
			w.scan = true
		}
		for _, d := range devs {
			info.tokens = append(info.tokens, advToken(d.Secret, n.instanceRaw[:]))
		}
	}
	w.adv = encodeBTInfo(info)
	return w
}

func (n *Node) btKick() {
	if n.btNotify == nil {
		return
	}
	select {
	case n.btNotify <- struct{}{}:
	default:
	}
}

// btLoop applies the wanted configuration to the driver, in order and
// outside of the node's locks.
func (n *Node) btLoop() {
	defer close(n.btDone)
	var cur btWant
	started := false
	for {
		select {
		case <-n.btNotify:
		case <-n.btQuit:
			if started {
				n.bt.Stop()
			}
			return
		}
		n.mu.Lock()
		w := n.btWantLocked()
		n.mu.Unlock()
		if !w.enabled {
			if started {
				n.bt.Stop()
				started = false
				cur = btWant{}
				n.mu.Lock()
				n.btState = ""
				n.mu.Unlock()
			}
			continue
		}
		if !started {
			n.bt.Start(n)
			started = true
		}
		if w.scan != cur.scan || !bytes.Equal(w.adv, cur.adv) {
			n.bt.Update(w.adv, w.scan)
			cur = w
		}
	}
}

// ---- host callbacks ---------------------------------------------------------

// BluetoothState implements BluetoothHost.
func (n *Node) BluetoothState(state string) {
	n.mu.Lock()
	if n.btState == state || n.transport != TransportBluetooth {
		n.mu.Unlock()
		return
	}
	n.btState = state
	if s := n.search; s != nil && s.bt && !s.passive && n.status == StatusSearching {
		n.detail = n.btDetailLocked(s)
	}
	n.mu.Unlock()
	n.logf("bluetooth: %s", state)
	n.emitState()
}

// BluetoothPeer implements BluetoothHost.
func (n *Node) BluetoothPeer(info []byte) bool {
	p, ok := parseBTInfo(info)
	if !ok || p.instance == n.instanceRaw {
		return false
	}
	n.mu.Lock()
	s := n.search
	busy := n.sess != nil || n.transport != TransportBluetooth
	n.mu.Unlock()
	if busy || s == nil || !s.bt || s.passive || !s.isReady() || s.ctx.Err() != nil {
		return false
	}
	if s.code != "" {
		if p.flags&btFlagPairing == 0 || !bytes.Equal(p.tag, s.keys.lanTag[:btTagLen]) {
			return false
		}
	} else {
		if p.flags&btFlagPaired == 0 || !n.btKnows(p) {
			return false
		}
	}
	key := hex.EncodeToString(p.instance[:])
	if p.flags&btFlagScanning != 0 && n.instance < key {
		// Both devices scan: the other one connects first. Connect only if
		// it does not do so (e.g. it cannot see us).
		if time.Since(s.btFirstSeen(key)) < btDialDelay {
			return false
		}
	}
	return s.btTry(key)
}

// btKnows reports whether the device that sent p is one of ours.
func (n *Node) btKnows(p btInfo) bool {
	for _, d := range n.paired.snapshot() {
		t := advToken(d.Secret, p.instance[:])
		for _, pt := range p.tokens {
			if hmac.Equal(t, pt) {
				return true
			}
		}
	}
	return false
}

// BluetoothConn implements BluetoothHost.
func (n *Node) BluetoothConn(c net.Conn, initiator bool, remote string) {
	s := n.currentSearch()
	if s == nil || !s.bt || s.ctx.Err() != nil {
		c.Close()
		return
	}
	go n.handleBT(s, c, initiator, remote)
}

// ---- connection --------------------------------------------------------------

type btHello struct {
	Mode   string   `json:"mode"` // pair | paired
	Tokens [][]byte `json:"tokens,omitempty"`
}

type btAccept struct {
	OK     bool   `json:"ok"`
	Index  int    `json:"index,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type btOutcome struct {
	pairing bool
	device  PairedDevice // the paired device (when not pairing)
}

func (n *Node) handleBT(s *search, c net.Conn, initiator bool, remote string) {
	var tc *tls.Conn
	if initiator {
		tc = tls.Client(c, clientTLS())
	} else {
		tc = tls.Server(c, serverTLS(n.cert))
	}
	ctx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
	err := tc.HandshakeContext(ctx)
	cancel()
	if err != nil {
		n.logf("bluetooth tls %s: %v", remote, err)
		c.Close()
		return
	}
	raw := &tlsRaw{Conn: tc, isInit: initiator, kind: "bluetooth", name: remote}
	var out btOutcome
	n.handleAuthed(s, raw, func() (PeerInfo, error) {
		var peer PeerInfo
		var err error
		out, peer, err = n.btAuthenticate(s, raw)
		return peer, err
	}, func(peer PeerInfo) {
		n.btChosen(raw, out, peer)
	})
}

// btAuthenticate agrees on what the connection is for (pairing with the
// code or a paired device) and runs the PAKE with the matching password.
func (n *Node) btAuthenticate(s *search, raw *tlsRaw) (btOutcome, PeerInfo, error) {
	var out btOutcome
	_ = raw.SetDeadline(time.Now().Add(20 * time.Second))
	defer func() { _ = raw.SetDeadline(time.Time{}) }()
	ekm, err := raw.exporter()
	if err != nil {
		return out, PeerInfo{}, err
	}
	var password string
	if raw.initiator() {
		hello := btHello{Mode: "pair"}
		var devs []PairedDevice
		if s.code == "" {
			hello.Mode = "paired"
			devs = n.paired.snapshot()
			for _, d := range devs {
				hello.Tokens = append(hello.Tokens, helloToken(d.Secret, ekm))
			}
		}
		if err := writeJSONFrame(raw, frBTHello, hello); err != nil {
			return out, PeerInfo{}, err
		}
		p, err := expectFrame(raw, frBTAccept)
		if err != nil {
			return out, PeerInfo{}, err
		}
		var acc btAccept
		if err := json.Unmarshal(p, &acc); err != nil {
			return out, PeerInfo{}, err
		}
		if !acc.OK {
			return out, PeerInfo{}, fmt.Errorf("%w: %s", errBTRejected, acc.Reason)
		}
		if s.code != "" {
			out.pairing, password = true, s.keys.code
		} else {
			if acc.Index < 0 || acc.Index >= len(devs) {
				return out, PeerInfo{}, errors.New("geçersiz eşleşme yanıtı")
			}
			out.device = devs[acc.Index]
			password = hex.EncodeToString(out.device.Secret)
		}
	} else {
		p, err := expectFrame(raw, frBTHello)
		if err != nil {
			return out, PeerInfo{}, err
		}
		var h btHello
		if err := json.Unmarshal(p, &h); err != nil {
			return out, PeerInfo{}, err
		}
		reject := func(reason string) error {
			_ = writeJSONFrame(raw, frBTAccept, btAccept{Reason: reason})
			return fmt.Errorf("%w: %s", errBTRejected, reason)
		}
		idx := 0
		switch {
		case h.Mode == "pair" && s.code != "":
			out.pairing, password = true, s.keys.code
		case h.Mode == "paired" && s.code == "":
			found := false
			devs := n.paired.snapshot()
		match:
			for i, tok := range h.Tokens {
				if i >= maxPaired*2 {
					break
				}
				for _, d := range devs {
					if hmac.Equal(tok, helloToken(d.Secret, ekm)) {
						out.device, idx, found = d, i, true
						break match
					}
				}
			}
			if !found {
				return out, PeerInfo{}, reject("bu cihazla eşleşme yok")
			}
			password = hex.EncodeToString(out.device.Secret)
		case h.Mode == "pair":
			return out, PeerInfo{}, reject("kodla eşleştirme beklenmiyor")
		default:
			return out, PeerInfo{}, reject("yeni bir eşleştirme bekleniyor")
		}
		if err := writeJSONFrame(raw, frBTAccept, btAccept{OK: true, Index: idx}); err != nil {
			return out, PeerInfo{}, err
		}
	}
	peer, err := authenticate(raw, password, n.myInfo())
	if err != nil {
		return out, PeerInfo{}, err
	}
	if peer.Device == "" {
		return out, PeerInfo{}, errors.New("karşı cihazın kimliği yok")
	}
	if !out.pairing && peer.Device != out.device.ID {
		return out, PeerInfo{}, errors.New("eşleşmiş cihazın kimliği uyuşmuyor")
	}
	return out, peer, nil
}

// btChosen runs when a Bluetooth connection has been chosen as the session
// (both sides agreed), just before the session starts.
func (n *Node) btChosen(raw *tlsRaw, out btOutcome, peer PeerInfo) {
	if !out.pairing {
		n.paired.seen(peer.Device, peer.Name, peer.Platform)
		return
	}
	cs := raw.ConnectionState()
	secret, err := cs.ExportKeyingMaterial(btPairLabel, nil, 32)
	if err != nil {
		n.logf("bluetooth pairing: %v", err)
		return
	}
	now := time.Now().UnixMilli()
	n.paired.add(PairedDevice{
		ID: peer.Device, Name: peer.Name, Platform: peer.Platform,
		Secret: secret, Added: now, LastSeen: now,
	})
	n.logf("bluetooth: paired with %s", peer.Name)
}

// ---- searches ---------------------------------------------------------------

// btTries remembers connection attempts and first sightings of devices
// during one search.
type btTries struct {
	mu    sync.Mutex
	tried map[string]time.Time
	seen  map[string]time.Time
}

func (s *search) btFirstSeen(key string) time.Time {
	s.bts.mu.Lock()
	defer s.bts.mu.Unlock()
	if s.bts.seen == nil {
		s.bts.seen = map[string]time.Time{}
	}
	t, ok := s.bts.seen[key]
	if !ok {
		t = time.Now()
		s.bts.seen[key] = t
	}
	return t
}

func (s *search) btTry(key string) bool {
	s.bts.mu.Lock()
	defer s.bts.mu.Unlock()
	if s.bts.tried == nil {
		s.bts.tried = map[string]time.Time{}
	}
	if t, ok := s.bts.tried[key]; ok && time.Since(t) < btRetry {
		return false
	}
	s.bts.tried[key] = time.Now()
	return true
}

// newBTSearchLocked installs a Bluetooth search. An empty code looks for
// paired devices; a passive search only waits for them (the node is idle).
func (n *Node) newBTSearchLocked(code string, passive bool) *search {
	s := n.newSearchLocked(code)
	s.bt, s.passive = true, passive
	return s
}

// btStartLocked enters Bluetooth mode: it looks for the paired devices if
// there are any, otherwise it waits.
func (n *Node) btStartLocked() *search {
	n.status, n.code, n.role, n.detail, n.reconnect = StatusIdle, "", "", "", false
	if n.paired.count() == 0 {
		return n.newBTSearchLocked("", true)
	}
	s := n.newBTSearchLocked("", false)
	n.status, n.role = StatusSearching, "paired"
	n.detail = n.btDetailLocked(s)
	return s
}

func (s *search) runBT() {
	if s.code != "" {
		s.keys = deriveKeys(s.code)
	}
	close(s.ready)
	// Advertise now that the discovery values are known.
	s.n.emitState()
	if s.passive || s.code != "" || s.ctx.Err() != nil {
		return
	}
	if !s.sleep(btActiveSearch) {
		return
	}
	n := s.n
	n.mu.Lock()
	if n.search != s || n.sess != nil {
		n.mu.Unlock()
		return
	}
	idle := n.newBTSearchLocked("", true)
	n.status, n.code, n.role, n.detail, n.reconnect = StatusIdle, "", "", "", false
	n.mu.Unlock()
	s.cancelExcept(nil)
	go idle.runBT()
	n.notice("warn", "Eşleşmiş cihaz bulunamadı. Diğer cihazda FastShare'in açık, Bluetooth modunun seçili ve cihazın yakında olduğundan emin olun; sonra Bağlan'a dokunun.")
	n.emitState()
}

func (n *Node) btDetailLocked(s *search) string {
	switch n.btState {
	case BTOff:
		return "Bluetooth kapalı. Açtığınızda arama kendiliğinden devam eder."
	case BTUnauthorized:
		return btPermissionHelp(n.opts.Platform)
	case BTUnsupported:
		return "Bu cihaz Bluetooth LE bağlantısını desteklemiyor."
	}
	switch {
	case s.code != "":
		return "Bluetooth ile yakındaki cihaz aranıyor… Diğer cihazda da Bluetooth açık ve FastShare'de Bluetooth modu seçili olmalı."
	case n.reconnect:
		return "Bağlantı koptu, Bluetooth ile yeniden bağlanılıyor…"
	default:
		return "Eşleşmiş cihaz Bluetooth ile aranıyor… Diğer cihazda FastShare açık ve Bluetooth modu seçili olmalı."
	}
}

func btPermissionHelp(platform string) string {
	switch platform {
	case "macos":
		return "FastShare'in Bluetooth izni yok: Sistem Ayarları → Gizlilik ve Güvenlik → Bluetooth bölümünde FastShare'i açın, ardından FastShare'i kapatıp yeniden açın."
	case "android":
		return "FastShare'in Bluetooth izni yok: Ayarlar → Uygulamalar → FastShare → İzinler bölümünden \"Yakındaki cihazlar\" (Android 11 ve öncesinde \"Konum\") iznini verin."
	default:
		return "FastShare'in Bluetooth kullanma izni yok."
	}
}

// btSessionEndLocked handles the end of a Bluetooth session; n.mu is held
// and released here. A lost connection is re-established with the paired
// device (the code is not needed any more); after a deliberate disconnect
// the node waits passively.
func (n *Node) btSessionEndLocked(reason endReason, err error) {
	var next *search
	switch {
	case n.closed || n.transport != TransportBluetooth:
		n.status, n.code, n.role, n.detail, n.reconnect = StatusIdle, "", "", "", false
	case reason == endError:
		next = n.newBTSearchLocked("", false)
		n.status, n.code, n.role, n.reconnect = StatusSearching, "", "paired", true
		n.detail = n.btDetailLocked(next)
	default:
		next = n.newBTSearchLocked("", true)
		n.status, n.code, n.role, n.detail, n.reconnect = StatusIdle, "", "", "", false
	}
	n.mu.Unlock()
	if reason == endError {
		n.logf("bluetooth session lost: %v", err)
	}
	if next != nil {
		go next.runBT()
	}
	if reason == endPeerBye {
		n.notice("info", "Karşı cihaz bağlantıyı kapattı.")
	}
	n.emitState()
}

// ---- public API ---------------------------------------------------------------

// SetTransport switches between the network (local network and Internet)
// and Bluetooth. The current connection or search is ended.
func (n *Node) SetTransport(t string) error {
	if t != TransportNetwork && t != TransportBluetooth {
		return fmt.Errorf("bilinmeyen bağlantı yöntemi: %q", t)
	}
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return errors.New("kapalı")
	}
	if n.transport == t {
		n.mu.Unlock()
		return nil
	}
	n.transport = t
	old, oldSess := n.search, n.sess
	n.search, n.sess = nil, nil
	n.status, n.code, n.role, n.detail, n.reconnect = StatusIdle, "", "", "", false
	var next *search
	if t == TransportBluetooth && n.bt != nil {
		next = n.btStartLocked()
	}
	n.mu.Unlock()
	if old != nil {
		old.cancelExcept(nil)
	}
	if oldSess != nil {
		oldSess.closeLocal()
	}
	if next != nil {
		go next.runBT()
	}
	n.emitState()
	return nil
}

// ConnectPaired looks for the paired devices over Bluetooth and connects to
// the first one found.
func (n *Node) ConnectPaired() error {
	n.mu.Lock()
	switch {
	case n.closed:
		n.mu.Unlock()
		return errors.New("kapalı")
	case n.transport != TransportBluetooth:
		n.mu.Unlock()
		return errBTNotSelected
	case n.bt == nil:
		n.mu.Unlock()
		return errBTUnsupported
	case n.paired.count() == 0:
		n.mu.Unlock()
		return errNoPaired
	case n.sess != nil:
		n.mu.Unlock()
		return nil
	}
	old := n.search
	s := n.newBTSearchLocked("", false)
	n.status, n.code, n.role, n.reconnect = StatusSearching, "", "paired", false
	n.detail = n.btDetailLocked(s)
	n.mu.Unlock()
	if old != nil {
		old.cancelExcept(nil)
	}
	go s.runBT()
	n.emitState()
	return nil
}

// PairedDevices returns the devices paired over Bluetooth.
func (n *Node) PairedDevices() []PairedInfo { return n.paired.infos() }

// ForgetDevice removes a paired device. A connection to it is closed.
func (n *Node) ForgetDevice(id string) {
	if !n.paired.remove(id) {
		return
	}
	n.mu.Lock()
	sess, s := n.sess, n.search
	empty := n.paired.count() == 0
	n.mu.Unlock()
	switch {
	case sess != nil && sess.search.bt && sess.peerInfo().Device == id:
		n.Stop()
	case sess == nil && s != nil && s.bt && s.code == "" && !s.passive && empty:
		n.Stop()
	default:
		n.emitState()
	}
}
