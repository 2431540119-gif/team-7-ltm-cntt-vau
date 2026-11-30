package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"ssh-manager/internal/server"
)

type fakeManagedKeyRemote struct {
	installCalls []managedKeyRemoteCall
	revokeCalls  []managedKeyRemoteCall
	verifyCalls  []managedKeyRemoteCall
	installErr   error
	revokeErr    error
	verifyErr    error
}

type managedKeyRemoteCall struct {
	host, user, keyPath, passphrase, publicKey string
	port                                       int
}

func (f *fakeManagedKeyRemote) InstallAuthorizedKey(host string, port int, user, authPath, passphrase, publicKey string) error {
	f.installCalls = append(f.installCalls, managedKeyRemoteCall{host, user, authPath, passphrase, publicKey, port})
	return f.installErr
}

func (f *fakeManagedKeyRemote) RevokeAuthorizedKey(host string, port int, user, authPath, passphrase, publicKey string) error {
	f.revokeCalls = append(f.revokeCalls, managedKeyRemoteCall{host, user, authPath, passphrase, publicKey, port})
	return f.revokeErr
}

func (f *fakeManagedKeyRemote) Verify(host string, port int, user, keyPath, passphrase string) error {
	f.verifyCalls = append(f.verifyCalls, managedKeyRemoteCall{host, user, keyPath, passphrase, "", port})
	return f.verifyErr
}

func setFakeManagedKeyRemote(t *testing.T, fake *fakeManagedKeyRemote) {
	t.Helper()
	old := keySSH
	keySSH = fake
	t.Cleanup(func() { keySSH = old })
}

func TestListenAddressRequiresLoopbackIP(t *testing.T) {
	tests := []struct {
		host    string
		want    string
		wantErr bool
	}{
		{host: "127.0.0.1", want: "127.0.0.1:8080"},
		{host: "127.20.30.40", want: "127.20.30.40:8080"},
		{host: "::1", want: "[::1]:8080"},
		{host: "0.0.0.0", wantErr: true},
		{host: "192.168.1.10", wantErr: true},
		{host: "localhost", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.host, func(t *testing.T) {
			got, err := listenAddress(tt.host, "8080")
			if (err != nil) != tt.wantErr {
				t.Fatalf("listenAddress(%q) error = %v, wantErr %v", tt.host, err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Fatalf("listenAddress(%q) = %q, want %q", tt.host, got, tt.want)
			}
		})
	}
}

func TestLocalBrowserOriginProtection(t *testing.T) {
	tests := []struct {
		name    string
		host    string
		origin  string
		fetch   string
		allowed bool
	}{
		{name: "same local origin", host: "127.0.0.1:8080", origin: "http://127.0.0.1:8080", allowed: true},
		{name: "local request without browser origin", host: "localhost:8080", allowed: true},
		{name: "foreign origin", host: "127.0.0.1:8080", origin: "http://attacker.example", allowed: false},
		{name: "foreign host for rebinding", host: "attacker.example:8080", origin: "http://attacker.example:8080", allowed: false},
		{name: "cross-site fetch", host: "127.0.0.1:8080", fetch: "cross-site", allowed: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://"+tt.host+"/api/execute", nil)
			req.Host = tt.host
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}
			if tt.fetch != "" {
				req.Header.Set("Sec-Fetch-Site", tt.fetch)
			}
			if got := isLocalBrowserRequest(req); got != tt.allowed {
				t.Fatalf("isLocalBrowserRequest() = %v, want %v", got, tt.allowed)
			}
		})
	}
}

// useTempData points the handlers at a temp dir holding one saved server "lab".
func useTempData(t *testing.T) {
	t.Helper()
	oldData := dataPath
	t.Cleanup(func() { dataPath = oldData })

	dir := t.TempDir()
	dataPath = filepath.Join(dir, "servers.json")
	if err := server.Save(dataPath, []server.Server{{Name: "lab", Host: "10.0.0.5", Port: 22, User: "root", KeyPath: "/tmp/id_ed25519"}}); err != nil {
		t.Fatal(err)
	}
}

func TestGetServersDoesNotExposeSecrets(t *testing.T) {
	useTempData(t)
	rec := httptest.NewRecorder()
	handleGetServers(rec, httptest.NewRequest(http.MethodGet, "/api/servers", nil))
	body := rec.Body.String()
	if strings.Contains(body, "passphrase") || strings.Contains(body, "password") || strings.Contains(body, "/tmp/id_ed25519") {
		t.Fatalf("private authentication data leaked to the browser: %s", body)
	}
}

func TestResolveTargetUsesSavedServer(t *testing.T) {
	useTempData(t)
	// Host and user in the request are ignored unless they are taken from the saved server.
	req := ExecuteRequest{ServerName: "lab", Host: "evil.example", Port: 2222, User: "x"}
	if err := resolveTarget(&req); err != nil {
		t.Fatal(err)
	}
	if req.Host != "10.0.0.5" || req.Port != 22 || req.User != "root" || req.KeyPath != "/tmp/id_ed25519" {
		t.Fatalf("unexpected target: %+v", req)
	}
}

func TestResolveTargetErrors(t *testing.T) {
	useTempData(t)
	req := ExecuteRequest{ServerName: "nope"}
	if err := resolveTarget(&req); err == nil {
		t.Fatal("unknown server should fail")
	}
	// An explicit ServerName takes precedence over untrusted host fields.
	req = ExecuteRequest{ServerName: "lab", Host: "h"}
	if err := resolveTarget(&req); err != nil || req.Host != "10.0.0.5" {
		t.Fatalf("saved server target should be enforced: %+v, %v", req, err)
	}
}

func TestResolveTargetUsesManagedKeyWithoutReturningPrivatePath(t *testing.T) {
	useTempData(t)
	store := managedKeyStore()
	key, err := store.Create("managed", "ED25519", "secret-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	servers, err := server.Load(dataPath)
	if err != nil {
		mu.Unlock()
		t.Fatal(err)
	}
	servers[0].KeyID = key.ID
	if err := server.Save(dataPath, servers); err != nil {
		mu.Unlock()
		t.Fatal(err)
	}
	mu.Unlock()

	req := ExecuteRequest{ServerName: "lab", Host: "attacker.example", KeyPath: "attacker.key"}
	if err := resolveTarget(&req); err != nil {
		t.Fatal(err)
	}
	privatePath, err := store.PrivateKeyPath(key.ID)
	if err != nil {
		t.Fatal(err)
	}
	if req.KeyID != key.ID || req.KeyPath != privatePath || req.Host != "10.0.0.5" {
		t.Fatalf("saved managed key was not resolved: %+v", req)
	}
}

func TestManagedKeyAPIExposesPublicMetadataOnly(t *testing.T) {
	useTempData(t)
	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"name":"web key","algorithm":"ED25519","passphrase":"secret-passphrase"}`)
	handleCreateManagedKey(rec, httptest.NewRequest(http.MethodPost, "/api/keys", body))
	if rec.Code != http.StatusOK {
		t.Fatalf("create key status = %d, body = %s", rec.Code, rec.Body.String())
	}
	response := rec.Body.String()
	if !strings.Contains(response, `"publicKey"`) || !strings.Contains(response, `"fingerprint"`) ||
		strings.Contains(response, "secret-passphrase") || strings.Contains(response, "PRIVATE KEY") {
		t.Fatalf("unexpected key API response: %s", response)
	}
}

func TestDeleteManagedKeyReportsServersBeforeDeletion(t *testing.T) {
	useTempData(t)
	store := managedKeyStore()
	key, err := store.Create("active", "ED25519", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetInstalledOn(key.ID, "lab", true); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	servers, err := server.Load(dataPath)
	if err != nil {
		mu.Unlock()
		t.Fatal(err)
	}
	servers[0].KeyID = key.ID
	if err := server.Save(dataPath, servers); err != nil {
		mu.Unlock()
		t.Fatal(err)
	}
	mu.Unlock()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/api/keys?id="+key.ID, nil)
	handleDeleteManagedKey(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "lab") {
		t.Fatalf("delete should report server use and refuse: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := store.Get(key.ID); err != nil {
		t.Fatalf("active private key was deleted: %v", err)
	}
}

func TestDeleteServerRefusesTrackedRemoteKey(t *testing.T) {
	useTempData(t)
	key, err := managedKeyStore().Create("installed", "ED25519", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := managedKeyStore().SetInstalledOn(key.ID, "lab", true); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	handleDeleteServer(rec, httptest.NewRequest(http.MethodDelete, "/api/servers?name=lab", nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete server with installed key status=%d body=%s", rec.Code, rec.Body.String())
	}
	servers, err := server.Load(dataPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 {
		t.Fatalf("server was deleted while its managed key remains installed: %+v", servers)
	}
}

func TestManagedKeyRotationInstallsNewAndRevokesOld(t *testing.T) {
	useTempData(t)
	store := managedKeyStore()
	oldKey, err := store.Create("old", "ED25519", "old-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	newKey, err := store.Create("new", "ED25519", "new-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetInstalledOn(oldKey.ID, "lab", true); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	servers, err := server.Load(dataPath)
	if err != nil {
		mu.Unlock()
		t.Fatal(err)
	}
	servers[0].KeyID = oldKey.ID
	if err := server.Save(dataPath, servers); err != nil {
		mu.Unlock()
		t.Fatal(err)
	}
	mu.Unlock()

	fake := &fakeManagedKeyRemote{}
	setFakeManagedKeyRemote(t, fake)
	body := strings.NewReader(`{"serverName":"lab","keyId":"` + newKey.ID + `","passphrase":"old-passphrase"}`)
	rec := httptest.NewRecorder()
	handleInstallManagedKey(rec, httptest.NewRequest(http.MethodPost, "/api/servers/key", body))
	if rec.Code != http.StatusOK {
		t.Fatalf("rotation status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(fake.installCalls) != 1 || fake.installCalls[0].publicKey != newKey.PublicKey ||
		fake.installCalls[0].passphrase != "old-passphrase" {
		t.Fatalf("new key was not installed with the bootstrap credential: %+v", fake.installCalls)
	}
	if len(fake.revokeCalls) != 1 || fake.revokeCalls[0].publicKey != oldKey.PublicKey {
		t.Fatalf("rotation did not target the old public key: %+v", fake.revokeCalls)
	}
	servers, err = server.Load(dataPath)
	if err != nil {
		t.Fatal(err)
	}
	if servers[0].KeyID != newKey.ID {
		t.Fatalf("server key ID = %q, want %q", servers[0].KeyID, newKey.ID)
	}
	oldStored, err := store.Get(oldKey.ID)
	if err != nil {
		t.Fatal(err)
	}
	newStored, err := store.Get(newKey.ID)
	if err != nil {
		t.Fatal(err)
	}
	if keyInstalledOn(oldStored, "lab") || !keyInstalledOn(newStored, "lab") {
		t.Fatalf("unexpected rotation tracking: old=%v new=%v", oldStored.InstalledOn, newStored.InstalledOn)
	}
	if strings.Contains(rec.Body.String(), "old-passphrase") || strings.Contains(rec.Body.String(), "new-passphrase") {
		t.Fatal("API response exposed a passphrase")
	}
}

func TestManualAttachAndRevokeManagedKey(t *testing.T) {
	useTempData(t)
	store := managedKeyStore()
	key, err := store.Create("manual", "ED25519", "attach-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeManagedKeyRemote{}
	setFakeManagedKeyRemote(t, fake)

	body := strings.NewReader(`{"serverName":"lab","keyId":"` + key.ID + `","passphrase":"attach-passphrase"}`)
	rec := httptest.NewRecorder()
	handleAttachManagedKey(rec, httptest.NewRequest(http.MethodPost, "/api/servers/key/attach", body))
	if rec.Code != http.StatusOK || len(fake.verifyCalls) != 1 || len(fake.installCalls) != 0 {
		t.Fatalf("manual attach failed: status=%d body=%s remote=%+v", rec.Code, rec.Body.String(), fake)
	}
	servers, err := server.Load(dataPath)
	if err != nil {
		t.Fatal(err)
	}
	if servers[0].KeyID != key.ID {
		t.Fatalf("manual attach did not bind key: %+v", servers[0])
	}

	body = strings.NewReader(`{"serverName":"lab","keyId":"` + key.ID + `","passphrase":"attach-passphrase"}`)
	rec = httptest.NewRecorder()
	handleRevokeManagedKey(rec, httptest.NewRequest(http.MethodDelete, "/api/servers/key", body))
	if rec.Code != http.StatusOK || len(fake.revokeCalls) != 1 || fake.revokeCalls[0].publicKey != key.PublicKey {
		t.Fatalf("managed key revoke failed: status=%d body=%s remote=%+v", rec.Code, rec.Body.String(), fake.revokeCalls)
	}
	servers, err = server.Load(dataPath)
	if err != nil {
		t.Fatal(err)
	}
	if servers[0].KeyID != "" {
		t.Fatalf("revoke did not detach managed key: %+v", servers[0])
	}
	stored, err := store.Get(key.ID)
	if err != nil {
		t.Fatal(err)
	}
	if keyInstalledOn(stored, "lab") {
		t.Fatalf("revoke did not clear install tracking: %v", stored.InstalledOn)
	}
}

func TestManagedKeyRotationReportsOldKeyRevokeFailure(t *testing.T) {
	useTempData(t)
	store := managedKeyStore()
	oldKey, err := store.Create("old", "ED25519", "")
	if err != nil {
		t.Fatal(err)
	}
	newKey, err := store.Create("new", "ED25519", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetInstalledOn(oldKey.ID, "lab", true); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	servers, err := server.Load(dataPath)
	if err != nil {
		mu.Unlock()
		t.Fatal(err)
	}
	servers[0].KeyID = oldKey.ID
	if err := server.Save(dataPath, servers); err != nil {
		mu.Unlock()
		t.Fatal(err)
	}
	mu.Unlock()

	fake := &fakeManagedKeyRemote{revokeErr: errors.New("test-only failure")}
	setFakeManagedKeyRemote(t, fake)
	body := strings.NewReader(`{"serverName":"lab","keyId":"` + newKey.ID + `"}`)
	rec := httptest.NewRecorder()
	handleInstallManagedKey(rec, httptest.NewRequest(http.MethodPost, "/api/servers/key", body))
	if rec.Code != http.StatusOK {
		t.Fatalf("rotation status=%d body=%s", rec.Code, rec.Body.String())
	}
	var response map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response["warning"] == nil {
		t.Fatalf("rotation failure to revoke old key was not reported: %s", rec.Body.String())
	}
	oldStored, err := store.Get(oldKey.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !keyInstalledOn(oldStored, "lab") {
		t.Fatal("old key must remain tracked when remote revocation fails")
	}
}

func TestAddServerRejectsDuplicateName(t *testing.T) {
	useTempData(t)
	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"name":"lab","host":"1.2.3.4"}`)
	handleAddServer(rec, httptest.NewRequest(http.MethodPost, "/api/servers", body))
	if rec.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d", rec.Code)
	}
}

func TestAddServerDoesNotAcceptClientManagedKeyID(t *testing.T) {
	useTempData(t)
	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"name":"new","host":"10.1.1.1","keyId":"attacker-selected"}`)
	handleAddServer(rec, httptest.NewRequest(http.MethodPost, "/api/servers", body))
	if rec.Code != http.StatusOK {
		t.Fatalf("add server status=%d body=%s", rec.Code, rec.Body.String())
	}
	servers, err := server.Load(dataPath)
	if err != nil {
		t.Fatal(err)
	}
	if servers[len(servers)-1].KeyID != "" {
		t.Fatalf("client-supplied key ID was trusted: %+v", servers[len(servers)-1])
	}
}
