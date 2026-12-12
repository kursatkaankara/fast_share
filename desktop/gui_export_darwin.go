//go:build darwin && cgo

package main

import "C"

import "time"

// Callbacks from the application event loop (gui_darwin.go); they run on
// the main thread.

//export fsGuiShow
func fsGuiShow() { go guiShow() }

//export fsGuiQuit
func fsGuiQuit() { go guiQuit() }

//export fsGuiTerminate
func fsGuiTerminate() { guiQuitAndWait(5 * time.Second) }
