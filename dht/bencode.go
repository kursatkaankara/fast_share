package dht

import (
	"bytes"
	"errors"
	"sort"
	"strconv"
)

// Minimal bencode implementation, sufficient for KRPC messages.
// Decoded values are: string ([]byte), int64, []any, map[string]any.

var errBencode = errors.New("bencode: malformed input")

func bencode(v any) []byte {
	var b bytes.Buffer
	encodeValue(&b, v)
	return b.Bytes()
}

func encodeValue(b *bytes.Buffer, v any) {
	switch x := v.(type) {
	case string:
		b.WriteString(strconv.Itoa(len(x)))
		b.WriteByte(':')
		b.WriteString(x)
	case []byte:
		b.WriteString(strconv.Itoa(len(x)))
		b.WriteByte(':')
		b.Write(x)
	case int:
		b.WriteByte('i')
		b.WriteString(strconv.Itoa(x))
		b.WriteByte('e')
	case int64:
		b.WriteByte('i')
		b.WriteString(strconv.FormatInt(x, 10))
		b.WriteByte('e')
	case []any:
		b.WriteByte('l')
		for _, e := range x {
			encodeValue(b, e)
		}
		b.WriteByte('e')
	case []string:
		b.WriteByte('l')
		for _, e := range x {
			encodeValue(b, e)
		}
		b.WriteByte('e')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('d')
		for _, k := range keys {
			encodeValue(b, k)
			encodeValue(b, x[k])
		}
		b.WriteByte('e')
	default:
		panic("bencode: unsupported type")
	}
}

func bdecode(data []byte) (any, error) {
	v, n, err := decodeValue(data, 0, 0)
	if err != nil {
		return nil, err
	}
	if n != len(data) {
		return nil, errBencode
	}
	return v, nil
}

func decodeValue(d []byte, i int, depth int) (any, int, error) {
	if depth > 16 || i >= len(d) {
		return nil, 0, errBencode
	}
	switch c := d[i]; {
	case c == 'i':
		end := bytes.IndexByte(d[i+1:], 'e')
		if end < 0 {
			return nil, 0, errBencode
		}
		n, err := strconv.ParseInt(string(d[i+1:i+1+end]), 10, 64)
		if err != nil {
			return nil, 0, errBencode
		}
		return n, i + end + 2, nil
	case c >= '0' && c <= '9':
		colon := bytes.IndexByte(d[i:], ':')
		if colon < 0 || colon > 10 {
			return nil, 0, errBencode
		}
		l, err := strconv.Atoi(string(d[i : i+colon]))
		if err != nil || l < 0 {
			return nil, 0, errBencode
		}
		start := i + colon + 1
		// Compare without adding: start+l can overflow on 32-bit platforms
		// (e.g. 32-bit Android) and turn a hostile length into a panic.
		if l > len(d)-start {
			return nil, 0, errBencode
		}
		return d[start : start+l], start + l, nil
	case c == 'l':
		var list []any
		i++
		for {
			if i >= len(d) {
				return nil, 0, errBencode
			}
			if d[i] == 'e' {
				return list, i + 1, nil
			}
			v, n, err := decodeValue(d, i, depth+1)
			if err != nil {
				return nil, 0, err
			}
			list = append(list, v)
			i = n
		}
	case c == 'd':
		m := map[string]any{}
		i++
		for {
			if i >= len(d) {
				return nil, 0, errBencode
			}
			if d[i] == 'e' {
				return m, i + 1, nil
			}
			k, n, err := decodeValue(d, i, depth+1)
			if err != nil {
				return nil, 0, err
			}
			ks, ok := k.([]byte)
			if !ok {
				return nil, 0, errBencode
			}
			v, n2, err := decodeValue(d, n, depth+1)
			if err != nil {
				return nil, 0, err
			}
			m[string(ks)] = v
			i = n2
		}
	default:
		return nil, 0, errBencode
	}
}

// helpers for reading decoded dictionaries

func dictGet(m map[string]any, key string) map[string]any {
	v, _ := m[key].(map[string]any)
	return v
}

func bytesGet(m map[string]any, key string) []byte {
	v, _ := m[key].([]byte)
	return v
}

func listGet(m map[string]any, key string) []any {
	v, _ := m[key].([]any)
	return v
}
