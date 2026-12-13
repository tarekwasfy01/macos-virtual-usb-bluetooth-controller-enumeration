package main

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The signed usbip-win2 driver package supplied with this build is embedded
// into the executable so the Install Driver button also works if the EXE is
// moved out of the ZIP directory.
//
//go:embed embedded_drivers/filter/* embedded_drivers/ude/*
var embeddedDrivers embed.FS

func extractEmbeddedDrivers() (string, error) {
	root, err := os.MkdirTemp("", "VirtualBluetoothDeviceStudio-driver-")
	if err != nil {
		return "", err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(root)
		}
	}()

	err = fs.WalkDir(embeddedDrivers, "embedded_drivers", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel := strings.TrimPrefix(path, "embedded_drivers/")
		if rel == "embedded_drivers" || rel == "" {
			return nil
		}
		out := filepath.Join(root, filepath.FromSlash(rel))
		if d.IsDir() {
			return os.MkdirAll(out, 0o755)
		}
		data, err := embeddedDrivers.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		return os.WriteFile(out, data, 0o644)
	})
	if err != nil {
		return "", fmt.Errorf("extract embedded drivers: %w", err)
	}
	cleanup = false
	return root, nil
}
