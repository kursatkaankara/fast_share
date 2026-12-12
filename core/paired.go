package core

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// PairedDevice is a device paired over Bluetooth. Pairing happens once with
// a code; afterwards both devices authenticate each other with Secret,
// which never leaves the devices.
type PairedDevice struct {
	ID       string `json:"id"` // the peer's persistent device id
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Secret   []byte `json:"secret"`
	Added    int64  `json:"added"`
	LastSeen int64  `json:"lastSeen,omitempty"`
}

// PairedInfo describes a paired device for the user interface.
type PairedInfo struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Added    int64  `json:"added"`
	LastSeen int64  `json:"lastSeen,omitempty"`
}

// maxPaired limits the number of paired devices (each one costs a few
// bytes in the Bluetooth discovery data).
const maxPaired = 32

// pairedStore keeps the paired devices in DataDir/paired-devices.json.
type pairedStore struct {
	path string // "" keeps the list in memory only
	logf func(string, ...any)

	mu   sync.Mutex
	list []PairedDevice
}

func loadPaired(dataDir string, logf func(string, ...any)) *pairedStore {
	ps := &pairedStore{logf: logf}
	if dataDir == "" {
		return ps
	}
	ps.path = filepath.Join(dataDir, "paired-devices.json")
	b, err := os.ReadFile(ps.path)
	if err != nil {
		return ps
	}
	var list []PairedDevice
	if err := json.Unmarshal(b, &list); err != nil {
		logf("paired devices: %v", err)
		return ps
	}
	for _, d := range list {
		if d.ID != "" && len(d.Secret) >= 32 {
			ps.list = append(ps.list, d)
		}
	}
	return ps
}

// saveLocked writes the list atomically. The file holds secrets, so it is
// readable by the user only.
func (ps *pairedStore) saveLocked() {
	if ps.path == "" {
		return
	}
	b, err := json.MarshalIndent(ps.list, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(ps.path), 0o700); err != nil {
		ps.logf("paired devices: %v", err)
		return
	}
	tmp := ps.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		ps.logf("paired devices: %v", err)
		return
	}
	if err := os.Rename(tmp, ps.path); err != nil {
		ps.logf("paired devices: %v", err)
		_ = os.Remove(tmp)
	}
}

func (ps *pairedStore) count() int {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return len(ps.list)
}

// snapshot returns a copy of the devices (including secrets).
func (ps *pairedStore) snapshot() []PairedDevice {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return append([]PairedDevice(nil), ps.list...)
}

func (ps *pairedStore) infos() []PairedInfo {
	ps.mu.Lock()
	out := make([]PairedInfo, 0, len(ps.list))
	for _, d := range ps.list {
		out = append(out, PairedInfo{ID: d.ID, Name: d.Name, Platform: d.Platform, Added: d.Added, LastSeen: d.LastSeen})
	}
	ps.mu.Unlock()
	sort.SliceStable(out, func(i, j int) bool {
		return max(out[i].LastSeen, out[i].Added) > max(out[j].LastSeen, out[j].Added)
	})
	return out
}

func (ps *pairedStore) get(id string) (PairedDevice, bool) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for _, d := range ps.list {
		if d.ID == id {
			return d, true
		}
	}
	return PairedDevice{}, false
}

// add stores a new pairing, replacing an older one with the same device.
func (ps *pairedStore) add(d PairedDevice) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	out := ps.list[:0]
	for _, old := range ps.list {
		if old.ID != d.ID {
			out = append(out, old)
		}
	}
	ps.list = append(out, d)
	if len(ps.list) > maxPaired {
		// Drop the device that was used least recently.
		oldest := 0
		for i, x := range ps.list {
			if max(x.LastSeen, x.Added) < max(ps.list[oldest].LastSeen, ps.list[oldest].Added) {
				oldest = i
			}
		}
		ps.list = append(ps.list[:oldest], ps.list[oldest+1:]...)
	}
	ps.saveLocked()
}

// seen updates name, platform and last connection time of a device.
func (ps *pairedStore) seen(id, name, platform string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for i := range ps.list {
		if ps.list[i].ID == id {
			if name != "" {
				ps.list[i].Name = name
			}
			if platform != "" {
				ps.list[i].Platform = platform
			}
			ps.list[i].LastSeen = time.Now().UnixMilli()
			ps.saveLocked()
			return
		}
	}
}

func (ps *pairedStore) remove(id string) bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for i, d := range ps.list {
		if d.ID == id {
			ps.list = append(ps.list[:i], ps.list[i+1:]...)
			ps.saveLocked()
			return true
		}
	}
	return false
}

// loadDeviceID returns the persistent random id of this installation,
// creating it on first use. Peers use it to recognise a paired device.
func loadDeviceID(dataDir string) string {
	var b [16]byte
	if dataDir != "" {
		p := filepath.Join(dataDir, "device-id")
		if s, err := os.ReadFile(p); err == nil {
			id := strings.TrimSpace(string(s))
			if raw, err := hex.DecodeString(id); err == nil && len(raw) == len(b) {
				return id
			}
		}
		_, _ = rand.Read(b[:])
		id := hex.EncodeToString(b[:])
		_ = os.MkdirAll(dataDir, 0o700)
		_ = os.WriteFile(p, []byte(id+"\n"), 0o600)
		return id
	}
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
