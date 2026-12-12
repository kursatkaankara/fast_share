package core

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"filippo.io/cpace"
)

// ProtocolVersion is the FastShare wire protocol version.
const ProtocolVersion = 1

// PeerInfo describes a device after authentication.
type PeerInfo struct {
	Instance string `json:"instance"`
	// Device is the persistent id of the installation (used to recognise
	// a paired device).
	Device   string `json:"device,omitempty"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Version  string `json:"version"`
	Proto    int    `json:"proto"`
}

var errWrongCode = errors.New("kod doğrulanamadı")

// errPakeUnconfirmed: the responder sent its key confirmation but the
// initiator never confirmed back. The initiator can check its guess of the
// code against that confirmation, so this counts as a guess, like a wrong
// code (see Node.authFailed).
var errPakeUnconfirmed = errors.New("PAKE doğrulaması tamamlanmadı")

func confirmMAC(key []byte, who string, msgA, msgB []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(who))
	m.Write(msgA)
	m.Write(msgB)
	return m.Sum(nil)
}

// authenticate runs CPace over c using the pairing code as password. The
// PAKE context includes the TLS exporter, binding the authentication to the
// encrypted channel. On success both sides exchange their PeerInfo.
func authenticate(c rawConn, password string, me PeerInfo) (PeerInfo, error) {
	deadline := time.Now().Add(15 * time.Second)
	_ = c.SetReadDeadline(deadline)
	_ = c.SetWriteDeadline(deadline)
	defer func() {
		_ = c.SetReadDeadline(time.Time{})
		_ = c.SetWriteDeadline(time.Time{})
	}()

	ekm, err := c.exporter()
	if err != nil {
		return PeerInfo{}, err
	}
	ci := cpace.NewContextInfo("fastshare-initiator", "fastshare-responder", append([]byte("fastshare/1|"), ekm...))

	var key []byte
	if c.initiator() {
		msgA, st, err := cpace.Start(password, ci)
		if err != nil {
			return PeerInfo{}, err
		}
		if err := writeFrame(c, frPakeA, msgA); err != nil {
			return PeerInfo{}, err
		}
		p, err := expectFrame(c, frPakeB)
		if err != nil {
			return PeerInfo{}, err
		}
		if len(p) <= 32 {
			return PeerInfo{}, errWrongCode
		}
		msgB, confB := p[:len(p)-32], p[len(p)-32:]
		key, err = st.Finish(msgB)
		if err != nil {
			return PeerInfo{}, errWrongCode
		}
		kc, err := hkdf.Key(sha256.New, key, nil, "fastshare confirm", 32)
		if err != nil {
			return PeerInfo{}, err
		}
		if !hmac.Equal(confB, confirmMAC(kc, "B", msgA, msgB)) {
			_ = writeFrame(c, frPakeFail, nil)
			return PeerInfo{}, errWrongCode
		}
		if err := writeFrame(c, frPakeC, confirmMAC(kc, "A", msgA, msgB)); err != nil {
			return PeerInfo{}, err
		}
	} else {
		msgA, err := expectFrame(c, frPakeA)
		if err != nil {
			return PeerInfo{}, err
		}
		msgB, k, err := cpace.Exchange(password, ci, msgA)
		if err != nil {
			return PeerInfo{}, errWrongCode
		}
		key = k
		kc, err := hkdf.Key(sha256.New, key, nil, "fastshare confirm", 32)
		if err != nil {
			return PeerInfo{}, err
		}
		if err := writeFrame(c, frPakeB, append(append([]byte(nil), msgB...), confirmMAC(kc, "B", msgA, msgB)...)); err != nil {
			return PeerInfo{}, err
		}
		t, confA, err := readFrame(c, nil)
		if err != nil {
			return PeerInfo{}, fmt.Errorf("%w: %w", errPakeUnconfirmed, err)
		}
		if t == frPakeFail {
			return PeerInfo{}, errWrongCode
		}
		if t != frPakeC {
			return PeerInfo{}, fmt.Errorf("%w: unexpected frame 0x%02x", errPakeUnconfirmed, t)
		}
		if !hmac.Equal(confA, confirmMAC(kc, "A", msgA, msgB)) {
			return PeerInfo{}, errWrongCode
		}
	}

	// Authenticated: exchange device information.
	if err := writeJSONFrame(c, frInfo, me); err != nil {
		return PeerInfo{}, err
	}
	p, err := expectFrame(c, frInfo)
	if err != nil {
		return PeerInfo{}, err
	}
	var peer PeerInfo
	if err := json.Unmarshal(p, &peer); err != nil {
		return PeerInfo{}, err
	}
	if peer.Instance == me.Instance {
		return PeerInfo{}, errors.New("kendine bağlantı")
	}
	if peer.Proto != ProtocolVersion {
		return PeerInfo{}, fmt.Errorf("uyumsuz sürüm (karşı taraf: %s). Lütfen iki cihazda da FastShare'i güncelleyin", peer.Version)
	}
	return peer, nil
}
