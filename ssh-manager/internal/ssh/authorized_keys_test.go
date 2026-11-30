package ssh

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"

	xssh "golang.org/x/crypto/ssh"
)

func TestAuthorizedKeyCommandsOnlyTargetExactLine(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := xssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSpace(string(xssh.MarshalAuthorizedKey(signer.PublicKey()))) + " ssh-manager:test"
	install := installAuthorizedKeyCommand(line)
	revoke := revokeAuthorizedKeyCommand(line)
	if !strings.Contains(install, `grep -Fqx '`) || !strings.Contains(install, `>> "$tmp"`) ||
		!strings.Contains(install, `mv -f "$tmp" "$file"`) {
		t.Fatalf("install command does not check and append one exact key: %s", install)
	}
	if !strings.Contains(revoke, `awk -v key='`) || !strings.Contains(revoke, `$0 != key`) {
		t.Fatalf("revoke command does not filter only the exact key: %s", revoke)
	}
	if strings.Contains(revoke, "authorized_keys.tmp") || strings.Contains(revoke, "rm -f \"$file\"") {
		t.Fatalf("revoke command should not delete or replace unrelated authorized_keys entries: %s", revoke)
	}
}

func TestCanonicalAuthorizedKeyRejectsShellInput(t *testing.T) {
	if _, err := canonicalAuthorizedKey("ssh-ed25519 AAAA\nrm -rf /"); err == nil {
		t.Fatal("multi-line key input must be rejected")
	}
	if _, err := canonicalAuthorizedKey("not a public key"); err == nil {
		t.Fatal("invalid key input must be rejected")
	}
}
