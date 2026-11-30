package ssh

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	xssh "golang.org/x/crypto/ssh"
)

func TestManagedKeyStoreCreateReadAndDelete(t *testing.T) {
	store := NewManagedKeyStore(filepath.Join(t.TempDir(), "keys"))
	key, err := store.Create("deployment", "ED25519", "not-stored-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	if key.ID == "" || key.Algorithm != "ED25519" || !strings.HasPrefix(key.Fingerprint, "SHA256:") {
		t.Fatalf("unexpected key metadata: %+v", key)
	}
	parsed, _, _, rest, err := xssh.ParseAuthorizedKey([]byte(key.PublicKey))
	if err != nil || len(rest) != 0 || xssh.FingerprintSHA256(parsed) != key.Fingerprint {
		t.Fatalf("public key or fingerprint is invalid: %v", err)
	}

	keys, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[0].ID != key.ID {
		t.Fatalf("unexpected key list: %+v", keys)
	}
	metadata, err := os.ReadFile(filepath.Join(store.dir, "keys.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(metadata), "not-stored-passphrase") ||
		strings.Contains(string(metadata), "PRIVATE KEY") {
		t.Fatal("metadata must not contain passphrase or private key material")
	}

	path, err := store.PrivateKeyPath(key.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loadPrivateKey(path, "not-stored-passphrase"); err != nil {
		t.Fatalf("generated private key could not be unlocked: %v", err)
	}
	if _, err := loadPrivateKey(path, "wrong-passphrase"); err == nil {
		t.Fatal("wrong passphrase should not unlock the key")
	} else if strings.Contains(err.Error(), "wrong-passphrase") {
		t.Fatal("private-key errors must not echo the passphrase")
	}

	if err := store.Delete(key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(key.ID); !os.IsNotExist(err) {
		t.Fatalf("deleted key should not be found, got %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("private key file should be deleted, got %v", err)
	}
}

func TestManagedKeyStoreSupportsRSA(t *testing.T) {
	store := NewManagedKeyStore(filepath.Join(t.TempDir(), "keys"))
	key, err := store.Create("rsa", "RSA", "")
	if err != nil {
		t.Fatal(err)
	}
	if key.Algorithm != "RSA" {
		t.Fatalf("algorithm = %q, want RSA", key.Algorithm)
	}
	path, err := store.PrivateKeyPath(key.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loadPrivateKey(path, ""); err != nil {
		t.Fatalf("RSA private key could not be read: %v", err)
	}
}

func TestManagedKeyStoreRejectsUnsupportedAlgorithm(t *testing.T) {
	store := NewManagedKeyStore(filepath.Join(t.TempDir(), "keys"))
	if _, err := store.Create("bad", "DSA", ""); err == nil {
		t.Fatal("unsupported algorithm should be rejected")
	}
}

func TestManagedKeyStoreTracksInstallAndRevoke(t *testing.T) {
	store := NewManagedKeyStore(filepath.Join(t.TempDir(), "keys"))
	key, err := store.Create("rotation", "ED25519", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetInstalledOn(key.ID, "server-a", true); err != nil {
		t.Fatal(err)
	}
	if err := store.SetInstalledOn(key.ID, "server-b", true); err != nil {
		t.Fatal(err)
	}
	if err := store.SetInstalledOn(key.ID, "server-a", true); err != nil {
		t.Fatal(err)
	}
	stored, err := store.Get(key.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.InstalledOn) != 2 || stored.InstalledOn[0] != "server-a" || stored.InstalledOn[1] != "server-b" {
		t.Fatalf("unexpected install tracking: %v", stored.InstalledOn)
	}
	if err := store.SetInstalledOn(key.ID, "server-a", false); err != nil {
		t.Fatal(err)
	}
	stored, err = store.Get(key.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.InstalledOn) != 1 || stored.InstalledOn[0] != "server-b" {
		t.Fatalf("revoke tracking was not updated: %v", stored.InstalledOn)
	}
}
