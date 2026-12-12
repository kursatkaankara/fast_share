// Command fastshare is the portable desktop program of FastShare. It runs a
// small local web server for its user interface and opens it in the default
// browser, so it needs no installation and no extra libraries on Windows,
// macOS or Linux.
package main

import (
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/kursatkaankara/fast_share/core"
	"github.com/kursatkaankara/fast_share/desktop/ble"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	var (
		portableDir = flag.String("portable-dir", "", "programın bulunduğu klasör (taşınabilir ayarlar için)")
		noBrowser   = flag.Bool("no-browser", false, "tarayıcıyı otomatik açma")
		port        = flag.Int("port", 47800, "arayüz için yerel port")
		verbose     = flag.Bool("verbose", false, "ayrıntılı günlük yaz")
		showVersion = flag.Bool("version", false, "sürümü yaz ve çık")
	)
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	setupConsole("FastShare")
	// On macOS the main thread runs the application event loop (menu bar
	// icon, reopening from Finder); the program itself runs beside it.
	runMain(func() { run(*portableDir, *noBrowser, *port, *verbose) })
}

// run is the program: it returns when FastShare is closed.
func run(portableDir string, noBrowser bool, port int, verbose bool) {
	if pingExisting(port) {
		fmt.Println("FastShare zaten çalışıyor; arayüz açılıyor…")
		showExisting(port)
		time.Sleep(500 * time.Millisecond)
		return
	}
	ln, uiPort, err := freeLoopbackListener(port)
	if err != nil {
		fatal("Yerel arayüz başlatılamadı: %v", err)
	}

	dir := portableDir
	if dir == "" {
		dir = programDir()
	}
	cfg := loadConfig(dir)
	settings := cfg.get()

	var tok [16]byte
	_, _ = rand.Read(tok[:])
	a := newApp(cfg, hex.EncodeToString(tok[:]), uiPort)

	var logf func(string, ...any)
	if verbose {
		logf = log.Printf
	}
	node, err := core.NewNode(core.Options{
		DeviceName: settings.DeviceName,
		Platform:   platformName,
		Version:    version,
		Sink:       &core.DirSink{Dir: cfg.receiveDir},
		OnEvent:    a.onEvent,
		Internet:   settings.Internet,
		Transport:  settings.Transport,
		Bluetooth:  ble.New(),
		DataDir:    cfg.dataDir(),
		Logf:       logf,
	})
	if err != nil {
		fatal("FastShare başlatılamadı: %v", err)
	}
	a.node = node
	setGUIHandlers(a.show, a.quit)

	srv := &http.Server{Handler: a.routes(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("arayüz sunucusu: %v", err)
		}
	}()

	fmt.Printf("FastShare %s çalışıyor.\n", version)
	fmt.Printf("Arayüz: http://127.0.0.1:%d\n", uiPort)
	if cfg.portable {
		fmt.Printf("Ayarlar: %s\n", cfg.dataDir())
	}
	fmt.Println("Kapatmak için arayüzün sağ üstündeki \"Programı kapat\" düğmesini kullanın veya bu pencereyi kapatın.")
	if !noBrowser {
		if err := openURL(a.uiURL()); err != nil {
			fmt.Printf("Tarayıcı açılamadı. Şu adresi açın: %s\n", a.uiURL())
		}
		go a.idleWatch()
	} else {
		fmt.Printf("Arayüz adresi: %s\n", a.uiURL())
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	select {
	case <-sig:
	case <-a.quitCh:
	}
	a.quit()
	node.Close()
	_ = srv.Close()
	fmt.Println("FastShare kapatıldı.")
}

// idleWatch exits the program when its interface has been closed for a long
// time and nothing is going on, so a forgotten background copy does not keep
// the USB stick busy forever.
func (a *app) idleWatch() {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for range t.C {
		if a.clientCount() > 0 {
			continue
		}
		a.mu.Lock()
		idleFor := time.Since(a.lastClient)
		a.mu.Unlock()
		if idleFor > 30*time.Minute && a.node.State().Status == core.StatusIdle {
			a.quit()
			return
		}
	}
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	fmt.Fprintln(os.Stderr, "Kapatmak için Enter'a basın…")
	var b [1]byte
	_, _ = os.Stdin.Read(b[:])
	os.Exit(1)
}
