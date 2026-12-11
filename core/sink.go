package core

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// IncomingFile describes a file the peer is about to send.
type IncomingFile struct {
	Name    string // sanitized base name
	RelPath string // sanitized relative directory ("" or "a/b"), always with '/'
	Size    int64  // -1 if unknown
}

// FileWriter receives the bytes of one incoming file.
type FileWriter interface {
	io.Writer
	// Commit finalizes the file and returns a user visible location.
	Commit() (string, error)
	// Abort discards the partial file.
	Abort()
}

// FileSink decides where incoming files are stored.
type FileSink interface {
	Create(f IncomingFile) (FileWriter, error)
}

var windowsReserved = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// SanitizeName makes a single path component safe on every platform.
func SanitizeName(name string) string {
	if !utf8.ValidString(name) {
		name = strings.ToValidUTF8(name, "_")
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case r < 32 || r == 127:
			continue
		case strings.ContainsRune(`<>:"/\|?*`, r):
			b.WriteRune('_')
		case unicode.Is(unicode.Cf, r): // bidi overrides and other invisible format characters
			continue
		default:
			b.WriteRune(r)
		}
	}
	s := strings.TrimRight(strings.TrimSpace(b.String()), ". ")
	if s == "" || s == "." || s == ".." {
		s = "dosya"
	}
	base := strings.ToUpper(strings.SplitN(s, ".", 2)[0])
	if windowsReserved[base] {
		s = "_" + s
	}
	// Keep names comfortably below common 255 byte limits.
	for len(s) > 200 {
		ext := filepath.Ext(s)
		if len(ext) > 20 {
			ext = ""
		}
		stem := strings.TrimSuffix(s, ext)
		_, size := utf8.DecodeLastRuneInString(stem)
		s = stem[:len(stem)-size] + ext
	}
	return s
}

// SanitizeRelPath cleans a relative directory path sent by the peer.
func SanitizeRelPath(rel string) string {
	rel = strings.ReplaceAll(rel, "\\", "/")
	var parts []string
	for _, p := range strings.Split(rel, "/") {
		p = strings.TrimSpace(p)
		if p == "" || p == "." || p == ".." {
			continue
		}
		parts = append(parts, SanitizeName(p))
		if len(parts) >= 16 {
			break
		}
	}
	return strings.Join(parts, "/")
}

// DirSink stores files in a directory on disk.
type DirSink struct {
	Dir func() string
}

type dirWriter struct {
	f       *os.File
	part    string
	dir     string
	name    string
	aborted bool
}

func (w *dirWriter) Write(p []byte) (int, error) { return w.f.Write(p) }

func (w *dirWriter) Commit() (string, error) {
	if err := w.f.Close(); err != nil {
		_ = os.Remove(w.part)
		return "", err
	}
	_ = os.Chmod(w.part, 0o644) // CreateTemp uses 0600
	final, err := uniquePath(w.dir, w.name)
	if err != nil {
		_ = os.Remove(w.part)
		return "", err
	}
	if err := os.Rename(w.part, final); err != nil {
		_ = os.Remove(w.part)
		return "", err
	}
	return final, nil
}

func (w *dirWriter) Abort() {
	if w.aborted {
		return
	}
	w.aborted = true
	_ = w.f.Close()
	_ = os.Remove(w.part)
}

// uniquePath returns dir/name, or "name (2).ext" etc. if it already exists.
func uniquePath(dir, name string) (string, error) {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; i < 10000; i++ {
		cand := name
		if i > 1 {
			cand = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		p := filepath.Join(dir, cand)
		if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
			return p, nil
		}
	}
	return "", errors.New("benzersiz dosya adı bulunamadı")
}

// Create implements FileSink.
func (s *DirSink) Create(f IncomingFile) (FileWriter, error) {
	dir := s.Dir()
	if f.RelPath != "" {
		dir = filepath.Join(dir, filepath.FromSlash(f.RelPath))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(dir, "."+f.Name+".*.fspart")
	if err != nil {
		// Very long names may not fit with the temp suffix.
		tmp, err = os.CreateTemp(dir, ".fastshare-*.fspart")
		if err != nil {
			return nil, err
		}
	}
	return &dirWriter{f: tmp, part: tmp.Name(), dir: dir, name: f.Name}, nil
}
