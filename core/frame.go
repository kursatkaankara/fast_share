package core

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Frame types of the FastShare wire protocol. Every frame is
//
//	type (1 byte) | payload length (4 bytes, big endian) | payload
//
// Control payloads are JSON; file data frames carry a 4 byte transfer id
// followed by raw bytes.
const (
	frPakeA     byte = 0x01 // CPace message A
	frPakeB     byte = 0x02 // CPace message B + confirmation of B
	frPakeC     byte = 0x03 // confirmation of A
	frInfo      byte = 0x04 // device info (JSON)
	frDecision  byte = 0x05 // arbiter decision: 1 accept, 0 reject
	frPakeFail  byte = 0x06 // the initiator could not verify the responder
	frBTHello   byte = 0x07 // Bluetooth: what the connection is for (JSON)
	frBTAccept  byte = 0x08 // Bluetooth: answer to frBTHello (JSON)
	frPing      byte = 0x10
	frPong      byte = 0x11
	frBye       byte = 0x12
	frText      byte = 0x20
	frFileBegin byte = 0x30
	frFileData  byte = 0x31
	frFileEnd   byte = 0x32
	frFileAck   byte = 0x33
	frFileStop  byte = 0x34
	frInfoUpd   byte = 0x40
)

const (
	frameHeader     = 5
	maxControlFrame = 4 << 20
	chunkSize       = 256 << 10
	maxFrame        = chunkSize + 64
)

var errFrameTooLarge = errors.New("frame too large")

func writeFrame(w io.Writer, typ byte, payload []byte) error {
	buf := make([]byte, frameHeader+len(payload))
	buf[0] = typ
	binary.BigEndian.PutUint32(buf[1:], uint32(len(payload)))
	copy(buf[frameHeader:], payload)
	_, err := w.Write(buf)
	return err
}

func writeJSONFrame(w io.Writer, typ byte, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeFrame(w, typ, b)
}

// readFrame reads one frame. buf is reused when large enough.
func readFrame(r io.Reader, buf []byte) (byte, []byte, error) {
	var hdr [frameHeader]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(hdr[1:])
	limit := uint32(maxControlFrame)
	if hdr[0] == frFileData {
		limit = maxFrame
	}
	if n > limit {
		return 0, nil, fmt.Errorf("%w: %d", errFrameTooLarge, n)
	}
	if cap(buf) < int(n) {
		buf = make([]byte, n)
	}
	buf = buf[:n]
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, nil, err
	}
	return hdr[0], buf, nil
}

func expectFrame(r io.Reader, typ byte) ([]byte, error) {
	t, p, err := readFrame(r, nil)
	if err != nil {
		return nil, err
	}
	if t != typ {
		return nil, fmt.Errorf("unexpected frame 0x%02x (want 0x%02x)", t, typ)
	}
	return p, nil
}
