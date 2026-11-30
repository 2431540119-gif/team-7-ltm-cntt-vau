//go:build windows

package ssh

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsPrivateKeyACLRejectsBroadReadAccess(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "private-key-*")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid.String()
	descriptor, err := windows.SecurityDescriptorFromString(
		fmt.Sprintf("O:%sD:P(A;;FA;;;%s)(A;;FR;;;BU)", sid, sid),
	)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(
		file.Name(),
		windows.SE_FILE_OBJECT,
		windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION),
		nil,
		nil,
		dacl,
		nil,
	); err != nil {
		t.Fatal(err)
	}
	if err := checkPrivateKeyPermissions(file); err == nil {
		t.Fatal("ACL granting Users read access must be rejected")
	}
}

func TestWindowsManagedKeyPermissionsAreRestricted(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys")
	if err := secureManagedKeyDirectory(dir); err != nil {
		t.Fatal(err)
	}
	file, err := os.CreateTemp(dir, "private-key-*")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := secureManagedKeyFile(file); err != nil {
		t.Fatalf("managed key ACL should be accepted: %v", err)
	}
}
