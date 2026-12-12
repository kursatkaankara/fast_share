package main

import (
	"sync"
	"time"
)

// Hooks for the platform's application event loop (macOS: menu bar icon,
// reopening the app from Finder, quitting at logout).
var gui struct {
	sync.Mutex
	show, quit func()
	done       chan struct{}
}

func init() { gui.done = make(chan struct{}) }

func setGUIHandlers(show, quit func()) {
	gui.Lock()
	gui.show, gui.quit = show, quit
	gui.Unlock()
}

func guiHandlers() (show, quit func()) {
	gui.Lock()
	defer gui.Unlock()
	return gui.show, gui.quit
}

// guiShow opens the interface, if the program is ready.
func guiShow() {
	if show, _ := guiHandlers(); show != nil {
		show()
	}
}

// guiQuit closes the program like the "Programı kapat" button.
func guiQuit() {
	if _, quit := guiHandlers(); quit != nil {
		quit()
	}
}

// guiQuitAndWait closes the program and waits (at most d) until it has
// shut down cleanly.
func guiQuitAndWait(d time.Duration) {
	_, quit := guiHandlers()
	if quit == nil {
		return
	}
	quit()
	select {
	case <-gui.done:
	case <-time.After(d):
	}
}
