//go:build !darwin || !cgo

package main

// runMain runs the program on the main goroutine.
func runMain(run func()) {
	run()
	close(gui.done)
}
