package core

import (
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"strings"

	"golang.org/x/crypto/argon2"
)

// CodeLength is the number of digits in a pairing code.
const CodeLength = 6

// GenerateCode returns a new random numeric pairing code.
func GenerateCode() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	n := binary.BigEndian.Uint64(b[:]) % 1_000_000
	s := make([]byte, CodeLength)
	for i := CodeLength - 1; i >= 0; i-- {
		s[i] = byte('0' + n%10)
		n /= 10
	}
	return string(s)
}

// NormalizeCode strips spaces and dashes and validates a pairing code.
func NormalizeCode(code string) (string, error) {
	var b strings.Builder
	for _, r := range code {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r >= '٠' && r <= '٩': // Arabic-Indic digits some keyboards produce
			b.WriteRune('0' + (r - '٠'))
		case r == ' ' || r == '-' || r == '.' || r == '\t':
		default:
			return "", errors.New("kod yalnızca rakamlardan oluşmalı")
		}
	}
	s := b.String()
	if len(s) != CodeLength {
		return "", errors.New("kod 6 haneli olmalı")
	}
	return s, nil
}

// FormatCode formats a code for display, e.g. "482 913".
func FormatCode(code string) string {
	if len(code) == CodeLength {
		return code[:3] + " " + code[3:]
	}
	return code
}

// codeKeys holds values derived from a pairing code.
type codeKeys struct {
	code     string   // normalized code, used as PAKE password
	lanTag   [16]byte // identifies the pairing in LAN discovery packets
	infoHash [20]byte // DHT rendezvous key
}

// deriveKeys derives the public rendezvous identifiers from the code using
// Argon2id, so that observing them on the network does not make it practical
// to recover the code within the pairing window. The code itself is only
// used inside the PAKE, which resists offline guessing.
func deriveKeys(code string) codeKeys {
	tag := argon2.IDKey([]byte(code), []byte("fastshare/v1/rendezvous"), 2, 32*1024, 2, 32)
	k := codeKeys{code: code}
	lan := sha256.Sum256(append([]byte("lan:"), tag...))
	copy(k.lanTag[:], lan[:16])
	k.infoHash = sha1.Sum(append([]byte("dht:"), tag...))
	return k
}
