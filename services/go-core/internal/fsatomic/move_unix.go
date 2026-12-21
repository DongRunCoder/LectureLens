//go:build !windows

package fsatomic

import (
	"errors"
	"os"
	"path/filepath"
)

// Move publishes a synchronized file or directory on the same volume.
func Move(source, destination string, replace bool) error {
	if !replace {
		if _, err := os.Lstat(destination); err == nil {
			return &os.LinkError{Op: "rename", Old: source, New: destination, Err: os.ErrExist}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.Rename(source, destination); err != nil {
		return err
	}
	parent, err := os.Open(filepath.Dir(destination))
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}
