package ssh

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCheckPrivateKeyPermissionsRejectsGroupAccess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows key permissions are enforced through file ACLs")
	}
	file, err := os.CreateTemp(t.TempDir(), "private-key-*")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	if err := file.Chmod(0644); err != nil {
		t.Fatal(err)
	}
	if err := checkPrivateKeyPermissions(file); err == nil {
		t.Fatal("expected group/other access to be rejected")
	}
}

func TestCheckPrivateKeyPermissionsAcceptsOwnerOnlyFile(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "private-key-*")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	if runtime.GOOS != "windows" {
		if err := file.Chmod(0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := checkPrivateKeyPermissions(file); err != nil {
		t.Fatalf("owner-only key should be accepted: %v", err)
	}
}

func TestOpenPrivateKeyFileValidatesPathsAndSymlinks(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "key")
	if err := os.WriteFile(target, []byte("key"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0600); err != nil {
		t.Fatal(err)
	}

	opened, err := openPrivateKeyFile(target)
	if err != nil {
		t.Fatalf("regular private key should open: %v", err)
	}
	opened.Close()

	if _, err := openPrivateKeyFile(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing private key should fail")
	}
	if _, err := openPrivateKeyFile(dir); err == nil {
		t.Fatal("directory must not be accepted as private key")
	}

	link := filepath.Join(dir, "key-link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symbolic links are unavailable in this environment: %v", err)
	}
	linked, err := openPrivateKeyFile(link)
	if err != nil {
		t.Fatalf("secure symbolic link target should open: %v", err)
	}
	linked.Close()

	broken := filepath.Join(dir, "broken-link")
	if err := os.Symlink(filepath.Join(dir, "missing-target"), broken); err != nil {
		t.Skipf("symbolic links are unavailable in this environment: %v", err)
	}
	if _, err := openPrivateKeyFile(broken); err == nil {
		t.Fatal("broken symbolic link should fail")
	}
}

func TestCheckPrivateKeyPermissionsDoesNotIgnoreStatErrors(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "key-*")
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := checkPrivateKeyPermissions(file); err == nil {
		t.Fatal("closed file permission check should return an error")
	}
}
