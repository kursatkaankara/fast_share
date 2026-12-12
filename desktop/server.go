package main

import (
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atotto/clipboard"

	"github.com/kursatkaankara/fast_share/core"
)

//go:embed web
var webFS embed.FS

type app struct {
	cfg     *config
	node    *core.Node
	token   string
	port    int
	quitCh  chan struct{}
	quitOne sync.Once

	mu         sync.Mutex
	clients    map[chan []byte]struct{}
	items      map[string]core.Event
	order      []string
	lastClient time.Time
	lastShow   time.Time
}

func newApp(cfg *config, token string, port int) *app {
	return &app{
		cfg:        cfg,
		token:      token,
		port:       port,
		quitCh:     make(chan struct{}),
		clients:    map[chan []byte]struct{}{},
		items:      map[string]core.Event{},
		lastClient: time.Now(),
	}
}

// cookieName includes the port: browsers share cookies between ports.
func (a *app) cookieName() string { return fmt.Sprintf("fs_t_%d", a.port) }

func (a *app) quit() { a.quitOne.Do(func() { close(a.quitCh) }) }

func (a *app) uiURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d/?k=%s", a.port, a.token)
}

// ---- events ----------------------------------------------------------------

func (a *app) onEvent(ev core.Event) {
	switch ev.Type {
	case "text":
		a.store("text:"+ev.Text.ID, ev)
		if ev.Text.Dir == "in" && a.cfg.get().AutoCopy {
			go func(t string) { _ = clipboard.WriteAll(t) }(ev.Text.Text)
		}
	case "transfer":
		a.store("transfer:"+ev.Transfer.ID, ev)
	}
	a.broadcast(ev)
}

func (a *app) store(key string, ev core.Event) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.items[key]; !ok {
		a.order = append(a.order, key)
		if len(a.order) > 300 {
			delete(a.items, a.order[0])
			a.order = a.order[1:]
		}
	}
	a.items[key] = ev
}

func (a *app) broadcast(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for ch := range a.clients {
		select {
		case ch <- b:
		default:
			// Slow client: drop it, the browser reconnects and gets a snapshot.
			delete(a.clients, ch)
			close(ch)
		}
	}
}

type settingsView struct {
	Settings
	ReceiveDir string `json:"receiveDir"`
	Portable   bool   `json:"portable"`
	PortableTo string `json:"portableDir"`
	// Translocated is true when macOS runs the app from a temporary copy.
	Translocated bool `json:"translocated"`
}

func (a *app) settingsView() settingsView {
	return settingsView{
		Settings:     a.cfg.get(),
		ReceiveDir:   a.cfg.receiveDir(),
		Portable:     a.cfg.portable,
		PortableTo:   filepath.Join(a.cfg.portableDir, "Alinanlar"),
		Translocated: a.cfg.translocated,
	}
}

func (a *app) snapshot() []byte {
	a.mu.Lock()
	items := make([]core.Event, 0, len(a.order))
	for _, k := range a.order {
		items = append(items, a.items[k])
	}
	a.mu.Unlock()
	b, _ := json.Marshal(map[string]any{
		"type":     "snapshot",
		"state":    a.node.State(),
		"settings": a.settingsView(),
		"items":    items,
		"version":  version,
		"platform": platformName,
	})
	return b
}

// ---- HTTP --------------------------------------------------------------------

func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(webFS, "web")
	files := http.FileServer(http.FS(static))

	mux.HandleFunc("GET /{$}", a.handleIndex)
	mux.Handle("GET /app.js", files)
	mux.Handle("GET /style.css", files)
	mux.Handle("GET /icon.svg", files)
	mux.HandleFunc("GET /api/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"app": "fastshare", "version": version})
	})
	mux.HandleFunc("POST /api/show", a.handleShow)

	api := func(pattern string, h http.HandlerFunc) {
		mux.HandleFunc(pattern, a.auth(h))
	}
	api("GET /api/events", a.handleEvents)
	api("POST /api/generate", a.handleGenerate)
	api("POST /api/join", a.handleJoin)
	api("POST /api/stop", func(w http.ResponseWriter, r *http.Request) { a.node.Stop(); writeJSON(w, ok()) })
	api("POST /api/transport", a.handleTransport)
	api("POST /api/connect-paired", func(w http.ResponseWriter, r *http.Request) {
		if err := a.node.ConnectPaired(); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, ok())
	})
	api("POST /api/forget", a.handleForget)
	api("POST /api/text", a.handleText)
	api("POST /api/send", a.handleSend)
	api("POST /api/cancel", a.handleCancel)
	api("POST /api/open", a.handleOpen)
	api("POST /api/reveal", a.handleOpen)
	api("POST /api/open-folder", a.handleOpenFolder)
	api("POST /api/settings", a.handleSettings)
	api("POST /api/pick-folder", a.handlePickFolder)
	api("POST /api/copy", a.handleCopy)
	api("POST /api/clear", a.handleClear)
	api("POST /api/quit", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, ok())
		go func() { time.Sleep(300 * time.Millisecond); a.quit() }()
	})
	return a.checkHost(mux)
}

// checkHost rejects requests whose Host header is not our loopback address,
// which defeats DNS rebinding attacks from web pages.
func (a *app) checkHost(next http.Handler) http.Handler {
	allowed := map[string]bool{
		fmt.Sprintf("127.0.0.1:%d", a.port): true,
		fmt.Sprintf("localhost:%d", a.port): true,
		fmt.Sprintf("[::1]:%d", a.port):     true,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowed[r.Host] {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// auth requires the session cookie, plus a custom header on POST requests
// (cross-site pages cannot set it without a CORS preflight we never allow).
func (a *app) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(a.cookieName())
		if err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(a.token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost && r.Header.Get("X-FastShare") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h(w, r)
	}
}

func (a *app) handleIndex(w http.ResponseWriter, r *http.Request) {
	if k := r.URL.Query().Get("k"); k != "" {
		if subtle.ConstantTimeCompare([]byte(k), []byte(a.token)) == 1 {
			http.SetCookie(w, &http.Cookie{
				Name: a.cookieName(), Value: a.token, Path: "/",
				HttpOnly: true, SameSite: http.SameSiteStrictMode,
			})
		}
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	if c, err := r.Cookie(a.cookieName()); err != nil || c.Value != a.token {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><meta charset="utf-8"><title>FastShare</title>
<body style="font-family:system-ui;display:grid;place-items:center;height:90vh;text-align:center">
<div><h2>FastShare</h2><p>Bu oturum sona ermiş.</p>
<button onclick="fetch('/api/show',{method:'POST',headers:{'X-FastShare':'1'}}).then(()=>window.close())" style="padding:10px 18px;font-size:16px">Arayüzü yeniden aç</button></div>`)
		return
	}
	b, err := webFS.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'")
	_, _ = w.Write(b)
}

// handleShow opens the interface in the browser. It needs no session cookie
// (a second copy of the program and the "session expired" page call it),
// but it requires the custom header: otherwise any web page could make the
// program open browser tabs, since cross-site pages may send simple POSTs.
func (a *app) handleShow(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-FastShare") != "1" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	a.show()
	writeJSON(w, ok())
}

// show opens the interface in the browser (at most once every 2 seconds).
func (a *app) show() {
	a.mu.Lock()
	tooSoon := time.Since(a.lastShow) < 2*time.Second
	if !tooSoon {
		a.lastShow = time.Now()
	}
	a.mu.Unlock()
	if !tooSoon {
		_ = openURL(a.uiURL())
	}
}

func (a *app) clientCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.clients)
}

func (a *app) handleEvents(w http.ResponseWriter, r *http.Request) {
	fl, okF := w.(http.Flusher)
	if !okF {
		http.Error(w, "streaming unsupported", 500)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	ch := make(chan []byte, 512)
	a.mu.Lock()
	a.clients[ch] = struct{}{}
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		if _, ok := a.clients[ch]; ok {
			delete(a.clients, ch)
		}
		a.lastClient = time.Now()
		a.mu.Unlock()
	}()
	fmt.Fprintf(w, "data: %s\n\n", a.snapshot())
	fl.Flush()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-a.quitCh:
			fmt.Fprint(w, "data: {\"type\":\"quit\"}\n\n")
			fl.Flush()
			return
		case b, open := <-ch:
			if !open {
				return
			}
			fmt.Fprintf(w, "data: %s\n\n", b)
			fl.Flush()
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		}
	}
}

func ok() map[string]any { return map[string]any{"ok": true} }

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
}

func readJSON(r *http.Request, v any) error {
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 2<<20)).Decode(v)
}

func (a *app) handleGenerate(w http.ResponseWriter, r *http.Request) {
	code, err := a.node.GenerateCode()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "code": code})
}

func (a *app) handleJoin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err := a.node.Join(req.Code); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, ok())
}

func (a *app) handleText(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text string `json:"text"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err := a.node.SendText(req.Text); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, ok())
}

// handleSend streams the request body (a file selected in the browser)
// directly to the peer. The request completes when the peer confirmed it.
func (a *app) handleSend(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	name := q.Get("name")
	if name == "" {
		writeErr(w, errors.New("dosya adı eksik"))
		return
	}
	size, err := strconv.ParseInt(q.Get("size"), 10, 64)
	if err != nil {
		size = -1
	}
	if err := a.node.SendFile(r.Context(), name, q.Get("rel"), size, r.Body); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, ok())
}

func (a *app) handleCancel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	a.node.CancelTransfer(req.ID)
	writeJSON(w, ok())
}

// handleOpen opens or reveals a received file. Only paths of files that were
// actually received can be opened.
func (a *app) handleOpen(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	a.mu.Lock()
	ev, found := a.items["transfer:"+req.ID]
	a.mu.Unlock()
	if !found || ev.Transfer.Path == "" {
		writeErr(w, errors.New("dosya bulunamadı"))
		return
	}
	path := ev.Transfer.Path
	if _, err := os.Stat(path); err != nil {
		writeErr(w, errors.New("dosya taşınmış veya silinmiş"))
		return
	}
	if strings.HasSuffix(r.URL.Path, "/reveal") {
		err := revealPath(path)
		if err != nil {
			writeErr(w, err)
			return
		}
	} else if err := openPath(path); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, ok())
}

func (a *app) handleOpenFolder(w http.ResponseWriter, r *http.Request) {
	dir := a.cfg.receiveDir()
	_ = os.MkdirAll(dir, 0o755)
	if err := openPath(dir); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, ok())
}

func (a *app) handleSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceName  *string `json:"deviceName"`
		ReceiveMode *string `json:"receiveMode"`
		CustomDir   *string `json:"customDir"`
		AutoCopy    *bool   `json:"autoCopy"`
		Internet    *bool   `json:"internet"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.CustomDir != nil {
		d := strings.TrimSpace(*req.CustomDir)
		if d != "" {
			if !filepath.IsAbs(d) {
				writeErr(w, errors.New("tam bir klasör yolu girin"))
				return
			}
			if err := os.MkdirAll(d, 0o755); err != nil || !writable(d) {
				writeErr(w, errors.New("bu klasöre yazılamıyor"))
				return
			}
		}
	}
	s := a.cfg.update(func(s *Settings) {
		if req.DeviceName != nil && strings.TrimSpace(*req.DeviceName) != "" {
			s.DeviceName = strings.TrimSpace(*req.DeviceName)
		}
		if req.ReceiveMode != nil {
			switch *req.ReceiveMode {
			case recvDownloads, recvCustom:
				s.ReceiveMode = *req.ReceiveMode
			case recvPortable:
				if a.cfg.portable {
					s.ReceiveMode = recvPortable
				}
			}
		}
		if req.CustomDir != nil {
			s.CustomDir = strings.TrimSpace(*req.CustomDir)
		}
		if req.AutoCopy != nil {
			s.AutoCopy = *req.AutoCopy
		}
		if req.Internet != nil {
			s.Internet = *req.Internet
		}
	})
	a.node.SetDeviceName(s.DeviceName)
	a.node.SetInternet(s.Internet)
	view := a.settingsView()
	a.broadcast(map[string]any{"type": "settings", "settings": view})
	writeJSON(w, map[string]any{"ok": true, "settings": view})
}

// handleTransport switches between the network and Bluetooth and remembers
// the choice.
func (a *app) handleTransport(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Transport string `json:"transport"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err := a.node.SetTransport(req.Transport); err != nil {
		writeErr(w, err)
		return
	}
	a.cfg.update(func(s *Settings) { s.Transport = req.Transport })
	view := a.settingsView()
	a.broadcast(map[string]any{"type": "settings", "settings": view})
	writeJSON(w, map[string]any{"ok": true, "settings": view})
}

func (a *app) handleForget(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	a.node.ForgetDevice(req.ID)
	writeJSON(w, ok())
}

func (a *app) handlePickFolder(w http.ResponseWriter, r *http.Request) {
	p, err := pickFolder()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "path": p})
}

func (a *app) handleCopy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text string `json:"text"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err := clipboard.WriteAll(req.Text); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, ok())
}

func (a *app) handleClear(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	var order []string
	for _, k := range a.order {
		if ev := a.items[k]; ev.Type == "transfer" && ev.Transfer.Status == core.TransferActive {
			order = append(order, k)
			continue
		}
		delete(a.items, k)
	}
	a.order = order
	a.mu.Unlock()
	a.broadcast(json.RawMessage(a.snapshot()))
	writeJSON(w, ok())
}

// pingExisting checks whether another FastShare instance listens on port.
func pingExisting(port int) bool {
	c := http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/api/ping", port))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var v struct {
		App string `json:"app"`
	}
	return json.NewDecoder(resp.Body).Decode(&v) == nil && v.App == "fastshare"
}

func showExisting(port int) {
	c := http.Client{Timeout: 2 * time.Second}
	req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/api/show", port), nil)
	if err != nil {
		return
	}
	req.Header.Set("X-FastShare", "1")
	resp, err := c.Do(req)
	if err == nil {
		resp.Body.Close()
	}
}

func freeLoopbackListener(port int) (net.Listener, int, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, 0, err
		}
	}
	return ln, ln.Addr().(*net.TCPAddr).Port, nil
}
