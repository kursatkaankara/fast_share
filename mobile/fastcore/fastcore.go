// Package fastcore exposes the FastShare engine to the Android app through
// gomobile. Only gomobile compatible types are used in the exported API;
// events are delivered as JSON strings.
package fastcore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/kursatkaankara/fast_share/core"
)

// version is set at build time with -ldflags "-X ...fastcore.version=...".
var version = "dev"

// Version returns the engine version.
func Version() string { return version }

// Platform is implemented by the Android app.
type Platform interface {
	// OnEvent receives engine events as JSON.
	OnEvent(eventJSON string)
	// OpenOutput creates the destination for an incoming file and returns a
	// writable file descriptor. Ownership of the descriptor passes to Go.
	OpenOutput(handle string, name string, relPath string, size int64) (int64, error)
	// FinishOutput is called after the descriptor has been closed. When ok is
	// false the partial file must be deleted. It returns a location string
	// shown to the user (for example a content:// URI).
	FinishOutput(handle string, ok bool) (string, error)
	// LocalAddresses returns the IPv4 addresses of the device, e.g.
	// "192.168.1.20/24 10.0.0.5/8".
	LocalAddresses() string
}

// Engine is a FastShare node for the Android app.
type Engine struct {
	node  *core.Node
	p     Platform
	queue chan sendJob

	mu      sync.Mutex
	pending int
}

type sendJob struct {
	f    *os.File
	name string
	size int64
}

// NewEngine creates the engine. dataDir is a private, writable directory.
// bt is the Bluetooth driver of the app, or nil when the device cannot use
// Bluetooth mode. transport is "network" or "bluetooth".
func NewEngine(p Platform, bt Bluetooth, deviceName string, dataDir string, internet bool, transport string) (*Engine, error) {
	if p == nil {
		return nil, errors.New("platform is nil")
	}
	e := &Engine{p: p, queue: make(chan sendJob, 1000)}
	var drv core.BluetoothDriver
	if bt != nil {
		drv = &btDriver{bt: bt}
	}
	n, err := core.NewNode(core.Options{
		DeviceName: deviceName,
		Platform:   "android",
		Version:    version,
		Sink:       &fdSink{p: p},
		OnEvent:    e.onEvent,
		Internet:   internet,
		Transport:  transport,
		Bluetooth:  drv,
		DataDir:    dataDir,
		Interfaces: e.interfaces,
		Logf:       log.Printf,
	})
	if err != nil {
		return nil, err
	}
	e.node = n
	go e.sender()
	return e, nil
}

func (e *Engine) onEvent(ev core.Event) {
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	e.p.OnEvent(string(b))
}

func (e *Engine) emitRaw(v any) {
	if b, err := json.Marshal(v); err == nil {
		e.p.OnEvent(string(b))
	}
}

func (e *Engine) interfaces() []netip.Prefix {
	var out []netip.Prefix
	for _, f := range strings.Fields(e.p.LocalAddresses()) {
		if p, err := netip.ParsePrefix(f); err == nil && p.Addr().Is4() {
			out = append(out, p)
		}
	}
	return out
}

// GenerateCode creates a pairing code and starts waiting for the peer.
func (e *Engine) GenerateCode() (string, error) { return e.node.GenerateCode() }

// Join starts searching for the device that created code.
func (e *Engine) Join(code string) error { return e.node.Join(code) }

// Stop cancels the search or disconnects.
func (e *Engine) Stop() { e.node.Stop() }

// Close shuts the engine down.
func (e *Engine) Close() { e.node.Close() }

// SendText sends a text message.
func (e *Engine) SendText(text string) error { return e.node.SendText(text) }

// SetDeviceName changes the name shown to peers.
func (e *Engine) SetDeviceName(name string) { e.node.SetDeviceName(name) }

// SetInternet enables or disables Internet rendezvous.
func (e *Engine) SetInternet(on bool) { e.node.SetInternet(on) }

// SetTransport selects "network" (local network and Internet) or
// "bluetooth". The current connection is ended.
func (e *Engine) SetTransport(t string) error { return e.node.SetTransport(t) }

// ConnectPaired looks for the paired devices over Bluetooth.
func (e *Engine) ConnectPaired() error { return e.node.ConnectPaired() }

// ForgetDevice removes a device paired over Bluetooth.
func (e *Engine) ForgetDevice(id string) { e.node.ForgetDevice(id) }

// CancelTransfer cancels a transfer by id.
func (e *Engine) CancelTransfer(id string) { e.node.CancelTransfer(id) }

// StateJSON returns the current state as JSON.
func (e *Engine) StateJSON() string {
	b, _ := json.Marshal(e.node.State())
	return string(b)
}

// SendFile queues a file for sending. fd is a readable file descriptor whose
// ownership passes to Go; size may be -1 if unknown. Files are sent one
// after another; progress is reported through events.
func (e *Engine) SendFile(fd int64, name string, size int64) {
	f := os.NewFile(uintptr(fd), name)
	if f == nil {
		return
	}
	e.mu.Lock()
	e.pending++
	n := e.pending
	e.mu.Unlock()
	e.emitQueue(n)
	select {
	case e.queue <- sendJob{f: f, name: name, size: size}:
	default:
		f.Close()
		e.done()
	}
}

func (e *Engine) emitQueue(n int) {
	e.emitRaw(map[string]any{"type": "queue", "queue": n})
}

func (e *Engine) done() {
	e.mu.Lock()
	e.pending--
	n := e.pending
	e.mu.Unlock()
	e.emitQueue(n)
}

func (e *Engine) sender() {
	for job := range e.queue {
		// Wait while (re)connecting; give up if the user stopped.
		for {
			st := e.node.State().Status
			if st == core.StatusConnected || st == core.StatusIdle {
				break
			}
			time.Sleep(300 * time.Millisecond)
		}
		if e.node.State().Status != core.StatusConnected {
			job.f.Close()
			e.done()
			e.emitRaw(core.Event{Type: "notice", Notice: &core.NoticeInfo{Level: "error", Message: job.name + " gönderilemedi: bağlı cihaz yok"}})
			continue
		}
		err := e.node.SendFile(context.Background(), job.name, "", job.size, job.f)
		job.f.Close()
		e.done()
		if err != nil {
			log.Printf("send %s: %v", job.name, err)
		}
	}
}

// fdSink stores incoming files through descriptors provided by Android
// (MediaStore on Android 10+, public Downloads folder before that).
type fdSink struct{ p Platform }

type fdWriter struct {
	f      *os.File
	handle string
	p      Platform
	closed bool
}

func newHandle() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *fdSink) Create(f core.IncomingFile) (core.FileWriter, error) {
	h := newHandle()
	fd, err := s.p.OpenOutput(h, f.Name, f.RelPath, f.Size)
	if err != nil {
		return nil, err
	}
	if fd < 0 {
		return nil, errors.New("dosya açılamadı")
	}
	file := os.NewFile(uintptr(fd), f.Name)
	if file == nil {
		return nil, errors.New("geçersiz dosya tanımlayıcısı")
	}
	return &fdWriter{f: file, handle: h, p: s.p}, nil
}

func (w *fdWriter) Write(b []byte) (int, error) { return w.f.Write(b) }

func (w *fdWriter) Commit() (string, error) {
	if err := w.f.Close(); err != nil {
		w.closed = true
		_, _ = w.p.FinishOutput(w.handle, false)
		return "", err
	}
	w.closed = true
	return w.p.FinishOutput(w.handle, true)
}

func (w *fdWriter) Abort() {
	if w.closed {
		return
	}
	w.closed = true
	_ = w.f.Close()
	_, _ = w.p.FinishOutput(w.handle, false)
}
