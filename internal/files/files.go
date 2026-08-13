// Package files writes whole files, so that a reader never sees half of one.
package files

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
)

// Write replaces the file at path. A new file has the permissions that the
// user's umask gives.
func Write(path string, data []byte) error { return write(path, data, 0o644, nil) }

// WritePrivate replaces the file at path with one that only the user can read,
// also when the old one was open to others.
func WritePrivate(path string, data []byte) error { return write(path, data, 0o600, restrict) }

func write(path string, data []byte, perm os.FileMode, protect func(*os.File) error) (err error) {
	temporary := path + "." + rand.Text() + ".tmp"
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm) //nolint:gosec // the user chooses the path
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(temporary))
		}
	}()
	if protect != nil {
		err = protect(file)
	}
	if err == nil {
		_, err = file.Write(data)
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	err = os.Rename(temporary, path)
	if err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}
