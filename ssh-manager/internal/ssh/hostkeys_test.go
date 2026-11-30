package ssh

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"testing"

	xssh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestKnownHostsRejectsUnknownAndChangedHostKeys(t *testing.T) {
	_, trustedKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	trustedSigner, err := xssh.NewSignerFromKey(trustedKey)
	if err != nil {
		t.Fatal(err)
	}
	_, changedKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	changedSigner, err := xssh.NewSignerFromKey(changedKey)
	if err != nil {
		t.Fatal(err)
	}

	knownHostsPath := filepath.Join(t.TempDir(), "known_hosts")
	entry := knownhosts.Line([]string{"[test.example]:2222"}, trustedSigner.PublicKey()) + "\n"
	if err := os.WriteFile(knownHostsPath, []byte(entry), 0600); err != nil {
		t.Fatal(err)
	}
	callback, err := newHostKeyCallback(knownHostsPath)
	if err != nil {
		t.Fatal(err)
	}
	addr := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 2222}
	if err := callback("test.example:2222", addr, trustedSigner.PublicKey()); err != nil {
		t.Fatalf("trusted host key should be accepted: %v", err)
	}
	if err := callback("test.example:2222", addr, changedSigner.PublicKey()); err == nil {
		t.Fatal("changed host key must be rejected")
	}
	if err := callback("unknown.example:2222", addr, trustedSigner.PublicKey()); err == nil {
		t.Fatal("unknown host key must not be trusted automatically")
	}
}
