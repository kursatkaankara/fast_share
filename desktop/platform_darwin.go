//go:build darwin

package main

import (
	"os/exec"
	"strings"
)

const platformName = "macos"

func setupConsole(string) {}

func openURL(url string) error     { return exec.Command("open", url).Start() }
func openPath(path string) error   { return exec.Command("open", path).Start() }
func revealPath(path string) error { return exec.Command("open", "-R", path).Start() }

func pickFolder() (string, error) {
	out, err := exec.Command("osascript",
		"-e", `tell application "System Events" to activate`,
		"-e", `POSIX path of (choose folder with prompt "FastShare: alınan dosyalar için klasör seçin")`).Output()
	if err != nil {
		// The user pressed Cancel (osascript exits with an error).
		return "", nil
	}
	return strings.TrimRight(strings.TrimSpace(string(out)), "/"), nil
}
