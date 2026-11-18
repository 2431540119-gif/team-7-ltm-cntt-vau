package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"ssh-manager/internal/server"
)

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

func TestAddServerRejectsDuplicateName(t *testing.T) {
	useTempData(t)
	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"name":"lab","host":"1.2.3.4"}`)
	handleAddServer(rec, httptest.NewRequest(http.MethodPost, "/api/servers", body))
	if rec.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d", rec.Code)
	}
}
