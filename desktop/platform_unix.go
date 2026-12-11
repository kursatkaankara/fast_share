//go:build !windows && !darwin

package main

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
)

const platformName = "linux"

func setupConsole(string) {}

func openURL(url string) error   { return exec.Command("xdg-open", url).Start() }
func openPath(path string) error { return exec.Command("xdg-open", path).Start() }

func revealPath(path string) error {
	// Ask the file manager to highlight the file, fall back to the folder.
	err := exec.Command("dbus-send", "--session", "--dest=org.freedesktop.FileManager1",
		"--type=method_call", "/org/freedesktop/FileManager1",
		"org.freedesktop.FileManager1.ShowItems", "array:string:file://"+path, "string:").Run()
	if err != nil {
		return openPath(filepath.Dir(path))
	}
	return nil
}

func pickFolder() (string, error) {
	if p, err := exec.LookPath("zenity"); err == nil {
		out, err := exec.Command(p, "--file-selection", "--directory", "--title=FastShare: klasör seçin").Output()
		if err != nil {
			return "", nil
		}
		return strings.TrimSpace(string(out)), nil
	}
	if p, err := exec.LookPath("kdialog"); err == nil {
		out, err := exec.Command(p, "--getexistingdirectory", ".", "--title", "FastShare: klasör seçin").Output()
		if err != nil {
			return "", nil
		}
		return strings.TrimSpace(string(out)), nil
	}
	return "", errors.New("klasör seçme penceresi bulunamadı (zenity/kdialog); yolu elle yazın")
}
