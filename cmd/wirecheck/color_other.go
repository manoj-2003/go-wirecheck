//go:build !windows

package main

import "os"

// enableANSI reports whether f is a terminal.
func enableANSI(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
