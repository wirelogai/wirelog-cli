//go:build windows

package dashboard

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// requirePrivateFile checks that only the current user has access. Windows
// has no permission bits: Go reports 0666 for every writable file.
func requirePrivateFile(t *testing.T, path string) {
	t.Helper()
	dacl, protected := readDACL(t, path)
	if !protected {
		t.Fatal("private file DACL still inherits directory access entries")
	}
	if dacl.AceCount != 1 {
		t.Fatalf("private file DACL has %d entries, want exactly 1", dacl.AceCount)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	err := windows.GetAce(dacl, 0, &ace)
	if err != nil {
		t.Fatalf("read private file ACE: %v", err)
	}
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
		t.Fatalf("private file ACE type = %d, want allow", ace.Header.AceType)
	}
	currentUser, err := windows.GetCurrentThreadEffectiveToken().GetTokenUser()
	if err != nil {
		t.Fatalf("get current Windows user: %v", err)
	}
	aceSID := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	if !currentUser.User.Sid.Equals(aceSID) {
		t.Fatal("private file ACE is not restricted to the current Windows user")
	}
}

// requirePublicFile checks that the file has the access its directory gives.
func requirePublicFile(t *testing.T, path string) {
	t.Helper()
	if _, protected := readDACL(t, path); protected {
		t.Fatal("public file DACL does not inherit directory access entries")
	}
}

func readDACL(t *testing.T, path string) (*windows.ACL, bool) {
	t.Helper()
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("read security descriptor: %v", err)
	}
	control, _, err := descriptor.Control()
	if err != nil {
		t.Fatalf("read security descriptor control: %v", err)
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		t.Fatalf("read DACL: %v", err)
	}
	return dacl, control&windows.SE_DACL_PROTECTED != 0
}
