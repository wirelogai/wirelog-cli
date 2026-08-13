//go:build !windows

package files

import "os"

func restrict(file *os.File) error {
	return file.Chmod(0o600)
}
