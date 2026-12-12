//go:build !darwin || !cgo

package ble

import "github.com/kursatkaankara/fast_share/core"

// New returns nil: this platform (or a build without cgo) has no Bluetooth
// support yet.
func New() core.BluetoothDriver { return nil }
