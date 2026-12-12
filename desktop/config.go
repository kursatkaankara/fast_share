package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/kursatkaankara/fast_share/core"
)

// Receive modes.
const (
	recvDownloads = "downloads" // ~/Downloads/FastShare on the current computer
	recvPortable  = "usb"       // next to the program (e.g. on the USB stick)
	recvCustom    = "custom"
)

// Settings are persisted as JSON in the data directory.
type Settings struct {
	DeviceName  string `json:"deviceName"`
	ReceiveMode string `json:"receiveMode"`
	CustomDir   string `json:"customDir"`
	AutoCopy    bool   `json:"autoCopy"`
	Internet    bool   `json:"internet"`
	// Transport is the connection method chosen by the user: "network"
	// (local network and Internet) or "bluetooth". It is kept until the
	// user changes it.
	Transport string `json:"transport"`
}

type config struct {
	mu          sync.Mutex
	path        string
	portableDir string // folder that contains the program
	portable    bool   // portableDir is writable
	// translocated: macOS runs the quarantined app from a temporary,
	// read-only copy (App Translocation), so the USB folder is not reachable.
	translocated bool
	s            Settings
}

func defaultDeviceName() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "Bilgisayar"
	}
	h = strings.TrimSuffix(h, ".local")
	h = strings.TrimSuffix(h, ".lan")
	return h
}

// programDir returns the folder the user sees the program in: the folder of
// the executable, or the folder containing the .app bundle on macOS.
func programDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	dir := filepath.Dir(exe)
	if runtime.GOOS == "darwin" {
		if i := strings.Index(dir, ".app/Contents/MacOS"); i >= 0 {
			return filepath.Dir(dir[:i+len(".app")])
		}
	}
	return dir
}

func writable(dir string) bool {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	f, err := os.CreateTemp(dir, ".write-test-*")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return true
}

func loadConfig(portableDir string) *config {
	c := &config{
		portableDir:  portableDir,
		translocated: runtime.GOOS == "darwin" && strings.Contains(portableDir, "/AppTranslocation/"),
	}
	dataDir := filepath.Join(portableDir, "FastShare-Data")
	if writable(dataDir) {
		c.portable = true
	} else {
		base, err := os.UserConfigDir()
		if err != nil {
			base = os.TempDir()
		}
		dataDir = filepath.Join(base, "FastShare")
		_ = os.MkdirAll(dataDir, 0o755)
	}
	c.path = filepath.Join(dataDir, "settings.json")
	c.s = Settings{ReceiveMode: recvDownloads, AutoCopy: true, Internet: true}
	if b, err := os.ReadFile(c.path); err == nil {
		_ = json.Unmarshal(b, &c.s)
	}
	if strings.TrimSpace(c.s.DeviceName) == "" {
		c.s.DeviceName = defaultDeviceName()
	}
	if c.s.ReceiveMode == recvPortable && !c.portable {
		c.s.ReceiveMode = recvDownloads
	}
	if c.s.Transport != core.TransportBluetooth {
		c.s.Transport = core.TransportNetwork
	}
	return c
}

func (c *config) dataDir() string { return filepath.Dir(c.path) }

func (c *config) get() Settings {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.s
}

func (c *config) update(f func(*Settings)) Settings {
	c.mu.Lock()
	defer c.mu.Unlock()
	f(&c.s)
	b, _ := json.MarshalIndent(c.s, "", "  ")
	// Written under the lock so that two concurrent updates cannot reach
	// the disk in the wrong order and leave the older settings saved.
	_ = os.WriteFile(c.path, b, 0o644)
	return c.s
}

func downloadsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return os.TempDir()
	}
	if runtime.GOOS == "linux" {
		// Respect XDG user dirs (localised folder names).
		if b, err := os.ReadFile(filepath.Join(home, ".config", "user-dirs.dirs")); err == nil {
			for _, line := range strings.Split(string(b), "\n") {
				if v, ok := strings.CutPrefix(strings.TrimSpace(line), "XDG_DOWNLOAD_DIR="); ok {
					v = strings.Trim(v, `"`)
					v = strings.Replace(v, "$HOME", home, 1)
					if st, err := os.Stat(v); err == nil && st.IsDir() {
						return v
					}
				}
			}
		}
	}
	return filepath.Join(home, "Downloads")
}

// receiveDir returns the folder for incoming files according to the settings.
func (c *config) receiveDir() string {
	s := c.get()
	switch s.ReceiveMode {
	case recvPortable:
		if c.portable {
			return filepath.Join(c.portableDir, "Alinanlar")
		}
	case recvCustom:
		if st, err := os.Stat(s.CustomDir); err == nil && st.IsDir() {
			return s.CustomDir
		}
	}
	return filepath.Join(downloadsDir(), "FastShare")
}
