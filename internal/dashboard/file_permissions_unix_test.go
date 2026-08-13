//go:build !windows

package dashboard

import (
	"os"
	"testing"
)

func requirePrivateFile(t *testing.T, path string) { requireMode(t, path, 0o600) }

func requirePublicFile(t *testing.T, path string) { requireMode(t, path, 0o644) }

func requireMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("stat output: %v", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != want {
		t.Fatalf("mode = %v, want a regular file with %v", info.Mode(), want)
	}
}
