//go:build !windows

package main

import "fmt"

func runGUI(listen, output string, verbose bool) error {
	return fmt.Errorf("GUI is only available on Windows")
}
