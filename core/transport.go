package core

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"net/netip"
	"syscall"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/kursatkaankara/fast_share/dht"
)

const alpn = "fastshare/1"

// rawConn is an encrypted (TLS 1.3 or QUIC) connection that has not been
// authenticated yet. Authentication happens with the PAKE, bound to the TLS
// session through an exported keying material.
type rawConn interface {
	io.ReadWriteCloser
	SetReadDeadline(t time.Time) error
	SetWriteDeadline(t time.Time) error
	exporter() ([]byte, error)
	initiator() bool
	via() string // "lan" or "internet"
	remote() string
}

func selfSignedCert() (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "fastshare"},
		DNSNames:     []string{"fastshare"},
		NotBefore:    time.Now().Add(-24 * time.Hour),
		NotAfter:     time.Now().Add(10 * 365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

func serverTLS(cert tls.Certificate) *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{alpn},
	}
}

func clientTLS() *tls.Config {
	return &tls.Config{
		// The peer is authenticated by the PAKE, which is bound to this TLS
		// session via ExportKeyingMaterial. A machine in the middle would end
		// up with two different TLS sessions and fail the PAKE confirmation.
		InsecureSkipVerify: true, //nolint:gosec
		MinVersion:         tls.VersionTLS13,
		NextProtos:         []string{alpn},
		ServerName:         "fastshare",
	}
}

func quicConfig() *quic.Config {
	return &quic.Config{
		HandshakeIdleTimeout:           8 * time.Second,
		MaxIdleTimeout:                 40 * time.Second,
		KeepAlivePeriod:                10 * time.Second,
		InitialStreamReceiveWindow:     4 << 20,
		MaxStreamReceiveWindow:         32 << 20,
		InitialConnectionReceiveWindow: 6 << 20,
		MaxConnectionReceiveWindow:     48 << 20,
		MaxIncomingStreams:             4,
		MaxIncomingUniStreams:          -1,
	}
}

const exporterLabel = "EXPORTER-fastshare-pake"

// tlsRaw is a TLS connection over TCP (local network) or over a Bluetooth
// L2CAP channel.
type tlsRaw struct {
	*tls.Conn
	isInit bool
	kind   string // "" (local network) or "bluetooth"
	name   string // remote device name for Bluetooth
}

func (t *tlsRaw) exporter() ([]byte, error) {
	cs := t.ConnectionState()
	return cs.ExportKeyingMaterial(exporterLabel, nil, 32)
}
func (t *tlsRaw) initiator() bool { return t.isInit }

func (t *tlsRaw) via() string {
	if t.kind != "" {
		return t.kind
	}
	return "lan"
}

func (t *tlsRaw) remote() string {
	if t.kind != "" {
		return t.name
	}
	return t.RemoteAddr().String()
}

// quicRaw is a single bidirectional QUIC stream (used over the Internet).
type quicRaw struct {
	*quic.Stream
	conn   *quic.Conn
	isInit bool
	kind   string
}

// QUIC application error codes used when closing a connection. Closing a
// QUIC connection discards stream data that is still in flight, so the bye
// frame written just before may never arrive; the close code itself tells
// the peer that the user disconnected on purpose.
const (
	quicCodeClosed quic.ApplicationErrorCode = 0
	quicCodeBye    quic.ApplicationErrorCode = 0x12 // same value as frBye
)

func (q *quicRaw) Close() error { return q.close(quicCodeClosed, "") }

// closeBye closes the connection telling the peer that the user ended the
// session (see isPeerBye).
func (q *quicRaw) closeBye() error { return q.close(quicCodeBye, "bye") }

// close closes the whole connection, which also ends the stream. The
// stream itself is not closed: SendStream.Close must not run concurrently
// with a Write, and a file sender may still be writing.
func (q *quicRaw) close(code quic.ApplicationErrorCode, msg string) error {
	return q.conn.CloseWithError(code, msg)
}

// isPeerBye reports whether a read error means that the peer ended the
// session deliberately: either its bye frame arrived, or its QUIC
// connection was closed with the bye code.
func isPeerBye(err error) bool {
	if errors.Is(err, errBye) {
		return true
	}
	var ae *quic.ApplicationError
	return errors.As(err, &ae) && ae.Remote && ae.ErrorCode == quicCodeBye
}
func (q *quicRaw) exporter() ([]byte, error) {
	cs := q.conn.ConnectionState().TLS
	return cs.ExportKeyingMaterial(exporterLabel, nil, 32)
}
func (q *quicRaw) initiator() bool { return q.isInit }
func (q *quicRaw) via() string     { return q.kind }
func (q *quicRaw) remote() string  { return q.conn.RemoteAddr().String() }

func classifyAddr(a net.Addr) string {
	if ua, ok := a.(*net.UDPAddr); ok {
		ip, _ := netip.AddrFromSlice(ua.IP)
		ip = ip.Unmap()
		if ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			return "lan"
		}
	}
	return "internet"
}

// openQUICStream turns a freshly dialed QUIC connection into a rawConn.
func openQUICStream(ctx context.Context, c *quic.Conn) (rawConn, error) {
	s, err := c.OpenStreamSync(ctx)
	if err != nil {
		return nil, err
	}
	// A stream only becomes visible to the peer once data is sent on it.
	if _, err := s.Write([]byte{0}); err != nil {
		return nil, err
	}
	return &quicRaw{Stream: s, conn: c, isInit: true, kind: classifyAddr(c.RemoteAddr())}, nil
}

func acceptQUICStream(ctx context.Context, c *quic.Conn) (rawConn, error) {
	s, err := c.AcceptStream(ctx)
	if err != nil {
		return nil, err
	}
	var b [1]byte
	if _, err := io.ReadFull(s, b[:]); err != nil {
		return nil, err
	}
	return &quicRaw{Stream: s, conn: c, isInit: false, kind: classifyAddr(c.RemoteAddr())}, nil
}

// Hole punching packets start with a zero byte, which QUIC never uses as the
// first byte of a packet (the fixed bit 0x40 is always set).
var punchPacket = []byte{0, 'F', 'S', 'P', 'U', 'N', 'C', 'H'}

func isPunch(b []byte) bool {
	return len(b) == len(punchPacket) && b[0] == 0 && string(b[1:]) == string(punchPacket[1:])
}

// demuxConn shares one UDP socket between QUIC and the DHT. DHT messages are
// handed to the DHT; everything else goes to QUIC. Using the same socket is
// essential: the DHT announces the NAT mapping of this very socket, which is
// what the peer punches through.
//
// It deliberately does not expose ReadMsgUDP, so quic-go reads through
// ReadFrom where the filtering happens.
type demuxConn struct {
	c     *net.UDPConn
	onDHT func(b []byte, from netip.AddrPort) bool
}

func (d *demuxConn) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		n, ap, err := d.c.ReadFromUDPAddrPort(p)
		if err != nil {
			return n, nil, err
		}
		b := p[:n]
		if n > 0 && b[0] == 0 && isPunch(b) {
			continue
		}
		if dht.IsPacket(b) && d.onDHT != nil {
			if d.onDHT(append([]byte(nil), b...), ap) {
				continue
			}
		}
		return n, net.UDPAddrFromAddrPort(ap), nil
	}
}

func (d *demuxConn) WriteTo(p []byte, addr net.Addr) (int, error) { return d.c.WriteTo(p, addr) }
func (d *demuxConn) Close() error                                 { return d.c.Close() }
func (d *demuxConn) LocalAddr() net.Addr                          { return d.c.LocalAddr() }
func (d *demuxConn) SetDeadline(t time.Time) error                { return d.c.SetDeadline(t) }
func (d *demuxConn) SetReadDeadline(t time.Time) error            { return d.c.SetReadDeadline(t) }
func (d *demuxConn) SetWriteDeadline(t time.Time) error           { return d.c.SetWriteDeadline(t) }
func (d *demuxConn) SetReadBuffer(n int) error                    { return d.c.SetReadBuffer(n) }
func (d *demuxConn) SetWriteBuffer(n int) error                   { return d.c.SetWriteBuffer(n) }
func (d *demuxConn) SyscallConn() (syscall.RawConn, error)        { return d.c.SyscallConn() }
