//go:build windows

package fsatomic

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func windowsLongPath(name string) (*uint16, error) {
	full, err := filepath.Abs(name)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(full, `\\?\`) {
		if strings.HasPrefix(full, `\\`) {
			full = `\\?\UNC\` + full[2:]
		} else {
			full = `\\?\` + full
		}
	}
	return windows.UTF16PtrFromString(full)
}

// Move publishes a synchronized file or directory on the same volume.
func Move(source, destination string, replace bool) error {
	from, err := windowsLongPath(source)
	if err != nil {
		return err
	}
	to, err := windowsLongPath(destination)
	if err != nil {
		return err
	}
	flags := uint32(windows.MOVEFILE_WRITE_THROUGH)
	if replace {
		flags |= windows.MOVEFILE_REPLACE_EXISTING
	}
	if err := windows.MoveFileEx(from, to, flags); err != nil {
		return &os.LinkError{Op: "rename", Old: source, New: destination, Err: err}
	}
	return nil
}
