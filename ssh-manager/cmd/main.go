package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"ssh-manager/internal/history"
	"ssh-manager/internal/server"
	"ssh-manager/internal/ssh"
)

var (
	historyStore = history.NewStore()
	dataPath     = "data/servers.json"
	webDir       = "web"

	// mu serializes access to the JSON data files.
	mu       sync.Mutex
	keyOpsMu sync.Mutex
	keyMu    sync.Mutex
	keySSH   managedKeyRemote = knownHostsManagedKeyRemote{}
)

type managedKeyRemote interface {
	InstallAuthorizedKey(host string, port int, user, authPath, passphrase, publicKey string) error
	RevokeAuthorizedKey(host string, port int, user, authPath, passphrase, publicKey string) error
	Verify(host string, port int, user, keyPath, passphrase string) error
}

type knownHostsManagedKeyRemote struct{}

func (knownHostsManagedKeyRemote) InstallAuthorizedKey(host string, port int, user, authPath, passphrase, publicKey string) error {
	return ssh.InstallAuthorizedKey(host, port, user, authPath, passphrase, publicKey)
}

func (knownHostsManagedKeyRemote) RevokeAuthorizedKey(host string, port int, user, authPath, passphrase, publicKey string) error {
	return ssh.RevokeAuthorizedKey(host, port, user, authPath, passphrase, publicKey)
}

func (knownHostsManagedKeyRemote) Verify(host string, port int, user, keyPath, passphrase string) error {
	_, err := ssh.Execute(host, port, user, keyPath, passphrase, "whoami")
	return err
}

func resolvePaths() {
	// If executed from repo root instead of ssh-manager directory
	if _, err := os.Stat("data"); os.IsNotExist(err) {
		if _, err := os.Stat("ssh-manager/data"); err == nil {
			dataPath = "ssh-manager/data/servers.json"
			webDir = "ssh-manager/web"
		}
	}
}

func listenAddress(bindHost, port string) (string, error) {
	bindHost = strings.TrimSpace(bindHost)
	ip := net.ParseIP(bindHost)
	if ip == nil || !ip.IsLoopback() {
		return "", fmt.Errorf("BIND_HOST must be a loopback IP address; unauthenticated access from other hosts is disabled")
	}
	return net.JoinHostPort(ip.String(), port), nil
}

func managedKeyStore() *ssh.ManagedKeyStore {
	return ssh.NewManagedKeyStore(filepath.Join(filepath.Dir(dataPath), "keys"))
}

func requireLocalBrowserOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLocalBrowserRequest(r) {
			http.Error(w, "Yêu cầu từ nguồn không được phép", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isLocalBrowserRequest(r *http.Request) bool {
	requestHost, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		requestHost = strings.Trim(r.Host, "[]")
	}
	ip := net.ParseIP(requestHost)
	if !strings.EqualFold(requestHost, "localhost") && (ip == nil || !ip.IsLoopback()) {
		return false
	}
	if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
		return false
	}

	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	parsedOrigin, err := url.Parse(origin)
	if err != nil || parsedOrigin.User != nil || parsedOrigin.Host == "" ||
		(parsedOrigin.Path != "" && parsedOrigin.Path != "/") ||
		parsedOrigin.RawQuery != "" || parsedOrigin.Fragment != "" {
		return false
	}
	expectedScheme := "http"
	if r.TLS != nil {
		expectedScheme = "https"
	}
	return parsedOrigin.Scheme == expectedScheme && strings.EqualFold(parsedOrigin.Host, r.Host)
}

type ExecuteRequest struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	User       string `json:"user"`
	KeyPath    string `json:"keyPath"`
	Passphrase string `json:"passphrase"`
	Command    string `json:"command"`
	ServerName string `json:"serverName"`
	KeyID      string `json:"keyId,omitempty"`
}

type ExecuteResponse struct {
	Success bool   `json:"success"`
	Output  string `json:"output"`
	Error   string `json:"error,omitempty"`
}

// serverView is a server as sent to the browser.
type serverView struct {
	Name   string `json:"name"`
	Host   string `json:"host"`
	Port   int    `json:"port"`
	User   string `json:"user,omitempty"`
	HasKey bool   `json:"hasKey"`
	KeyID  string `json:"keyId,omitempty"`
}

func serverViews(servers []server.Server) ([]serverView, error) {
	views := make([]serverView, len(servers))
	for i, s := range servers {
		keyPath := s.KeyPath
		if s.KeyID != "" {
			keyMu.Lock()
			managedPath, err := managedKeyStore().PrivateKeyPath(s.KeyID)
			keyMu.Unlock()
			if err != nil {
				return nil, fmt.Errorf("server %q có managed key không khả dụng: %w", s.Name, err)
			}
			keyPath = managedPath
		} else if keyPath == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, fmt.Errorf("không xác định được thư mục người dùng: %w", err)
			}
			for _, name := range []string{"id_ed25519", "id_rsa"} {
				candidate := filepath.Join(home, ".ssh", name)
				if _, err := os.Stat(candidate); err == nil {
					keyPath = candidate
					break
				} else if !os.IsNotExist(err) {
					return nil, fmt.Errorf("không thể kiểm tra key mặc định: %w", err)
				}
			}
		}
		var statErr error
		if keyPath != "" {
			_, statErr = os.Stat(keyPath)
		} else {
			statErr = os.ErrNotExist
		}
		if statErr != nil && !os.IsNotExist(statErr) {
			return nil, fmt.Errorf("không thể kiểm tra key cho server %q: %w", s.Name, statErr)
		}
		views[i] = serverView{
			Name: s.Name, Host: s.Host, Port: s.Port, User: s.User,
			HasKey: statErr == nil, KeyID: s.KeyID,
		}
	}
	return views, nil
}

// resolveTarget fills a request that names a saved server.
// Host, port, user and private-key path come from the saved entry.
func resolveTarget(req *ExecuteRequest) error {
	if req.ServerName == "" {
		return nil
	}
	mu.Lock()
	defer mu.Unlock()
	servers, err := server.Load(dataPath)
	if err != nil {
		return fmt.Errorf("Không thể đọc danh sách server: %v", err)
	}
	for _, s := range servers {
		if s.Name != req.ServerName {
			continue
		}
		req.Host, req.Port, req.User, req.KeyPath = s.Host, s.Port, s.User, s.KeyPath
		req.KeyID = s.KeyID
		if s.KeyID != "" {
			keyMu.Lock()
			keyPath, err := managedKeyStore().PrivateKeyPath(s.KeyID)
			keyMu.Unlock()
			if err != nil {
				return fmt.Errorf("managed key không khả dụng cho server %q: %w", s.Name, err)
			}
			req.KeyPath = keyPath
		}
		return nil
	}
	return fmt.Errorf("Không tìm thấy server %q", req.ServerName)
}

func handleGetServers(w http.ResponseWriter, r *http.Request) {
	mu.Lock()
	defer mu.Unlock()
	servers, err := server.Load(dataPath)
	if err != nil {
		http.Error(w, fmt.Sprintf("Không thể đọc danh sách server: %v", err), http.StatusInternalServerError)
		return
	}
	views, err := serverViews(servers)
	if err != nil {
		http.Error(w, fmt.Sprintf("Không thể kiểm tra key server: %v", err), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(views)
}

func handleAddServer(w http.ResponseWriter, r *http.Request) {
	var newServer server.Server
	if err := json.NewDecoder(r.Body).Decode(&newServer); err != nil {
		http.Error(w, "Dữ liệu JSON không hợp lệ", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(newServer.Host) == "" {
		http.Error(w, "Host không được để trống", http.StatusBadRequest)
		return
	}
	if newServer.Port <= 0 {
		newServer.Port = 22
	}
	if strings.TrimSpace(newServer.Name) == "" {
		newServer.Name = fmt.Sprintf("%s:%d", newServer.Host, newServer.Port)
	}
	newServer.KeyID = ""

	mu.Lock()
	defer mu.Unlock()
	servers, err := server.Load(dataPath)
	if err != nil {
		http.Error(w, fmt.Sprintf("Không thể đọc danh sách server: %v", err), http.StatusInternalServerError)
		return
	}
	for _, s := range servers {
		if s.Name == newServer.Name {
			http.Error(w, fmt.Sprintf("Tên server %q đã tồn tại", newServer.Name), http.StatusConflict)
			return
		}
	}
	servers = append(servers, newServer)
	views, err := serverViews(servers)
	if err != nil {
		http.Error(w, fmt.Sprintf("Không thể kiểm tra key server: %v", err), http.StatusInternalServerError)
		return
	}
	if err := server.Save(dataPath, servers); err != nil {
		http.Error(w, fmt.Sprintf("Không thể lưu server: %v", err), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(views)
}

func handleDeleteServer(w http.ResponseWriter, r *http.Request) {
	keyOpsMu.Lock()
	defer keyOpsMu.Unlock()
	name := r.URL.Query().Get("name")
	if name == "" {
		http.Error(w, "Thiếu tham số name", http.StatusBadRequest)
		return
	}

	mu.Lock()
	defer mu.Unlock()
	servers, err := server.Load(dataPath)
	if err != nil {
		http.Error(w, "Lỗi đọc file", http.StatusInternalServerError)
		return
	}
	keyMu.Lock()
	keys, keyErr := managedKeyStore().List()
	keyMu.Unlock()
	if keyErr != nil {
		http.Error(w, "Không thể kiểm tra key đã cài", http.StatusInternalServerError)
		return
	}
	for _, key := range keys {
		if keyInstalledOn(key, name) {
			http.Error(w, "Hãy thu hồi managed public key khỏi server trước khi xóa server", http.StatusConflict)
			return
		}
	}

	filtered := make([]server.Server, 0)
	for _, s := range servers {
		if s.Name != name {
			filtered = append(filtered, s)
		} else if s.KeyID != "" {
			http.Error(w, "Hãy thu hồi hoặc gỡ managed key khỏi server trước khi xóa server", http.StatusConflict)
			return
		}
	}

	views, err := serverViews(filtered)
	if err != nil {
		http.Error(w, fmt.Sprintf("Không thể kiểm tra key server: %v", err), http.StatusInternalServerError)
		return
	}
	if err := server.Save(dataPath, filtered); err != nil {
		http.Error(w, "Lỗi lưu file", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(views)
}

func writeExecuteError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(ExecuteResponse{Success: false, Error: message})
}

func handleExecute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeExecuteError(w, http.StatusMethodNotAllowed, "Phương thức không được hỗ trợ")
		return
	}

	var req ExecuteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeExecuteError(w, http.StatusBadRequest, fmt.Sprintf("Dữ liệu JSON không hợp lệ: %v", err))
		return
	}
	if err := resolveTarget(&req); err != nil {
		writeExecuteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Host) == "" || strings.TrimSpace(req.User) == "" || strings.TrimSpace(req.Command) == "" {
		writeExecuteError(w, http.StatusBadRequest, "Cần nhập Host, User và Lệnh thực thi")
		return
	}
	output, err := ssh.Execute(req.Host, req.Port, req.User, req.KeyPath, req.Passphrase, req.Command)
	if err != nil {
		target := fmt.Sprintf("%s@%s:%d", req.User, req.Host, req.Port)
		historyStore.Add(target, req.Command, err.Error(), false)
		writeExecuteError(w, http.StatusBadGateway, err.Error())
		return
	}
	res := ExecuteResponse{
		Success: true,
		Output:  output,
	}

	target := fmt.Sprintf("%s@%s:%d", req.User, req.Host, req.Port)
	historyStore.Add(target, req.Command, output, true)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(res)
}

func handleTestConnection(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeExecuteError(w, http.StatusMethodNotAllowed, "Phương thức không được hỗ trợ")
		return
	}

	var req ExecuteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeExecuteError(w, http.StatusBadRequest, fmt.Sprintf("Dữ liệu JSON không hợp lệ: %v", err))
		return
	}
	if err := resolveTarget(&req); err != nil {
		writeExecuteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Host) == "" || strings.TrimSpace(req.User) == "" {
		writeExecuteError(w, http.StatusBadRequest, "Cần nhập Host và User")
		return
	}
	output, err := ssh.Execute(req.Host, req.Port, req.User, req.KeyPath, req.Passphrase, "whoami")
	if err != nil {
		writeExecuteError(w, http.StatusBadGateway, err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(ExecuteResponse{
		Success: true,
		Output:  strings.TrimSpace(output),
	})
}

func handleHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(historyStore.All())
}

type managedKeyView struct {
	ssh.ManagedKey
	InUseBy []string `json:"inUseBy"`
}

func keyInstalledOn(key ssh.ManagedKey, serverName string) bool {
	for _, name := range key.InstalledOn {
		if name == serverName {
			return true
		}
	}
	return false
}

func writeKeyError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}

func handleGetManagedKeys(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeKeyError(w, http.StatusMethodNotAllowed, "Phương thức không được hỗ trợ")
		return
	}
	keyOpsMu.Lock()
	defer keyOpsMu.Unlock()

	mu.Lock()
	servers, err := server.Load(dataPath)
	mu.Unlock()
	if err != nil {
		writeKeyError(w, http.StatusInternalServerError, "Không thể đọc danh sách server")
		return
	}
	keyMu.Lock()
	keys, err := managedKeyStore().List()
	keyMu.Unlock()
	if err != nil {
		writeKeyError(w, http.StatusInternalServerError, fmt.Sprintf("Không thể đọc kho key: %v", err))
		return
	}

	views := make([]managedKeyView, len(keys))
	for i, key := range keys {
		views[i].ManagedKey = key
		views[i].InUseBy = []string{}
		for _, saved := range servers {
			if saved.KeyID == key.ID {
				views[i].InUseBy = append(views[i].InUseBy, saved.Name)
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(views)
}

func handleCreateManagedKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeKeyError(w, http.StatusMethodNotAllowed, "Phương thức không được hỗ trợ")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	var req struct {
		Name       string `json:"name"`
		Algorithm  string `json:"algorithm"`
		Passphrase string `json:"passphrase"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeKeyError(w, http.StatusBadRequest, "Dữ liệu tạo key không hợp lệ")
		return
	}
	keyMu.Lock()
	key, err := managedKeyStore().Create(req.Name, req.Algorithm, req.Passphrase)
	keyMu.Unlock()
	if err != nil {
		writeKeyError(w, http.StatusBadRequest, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(managedKeyView{ManagedKey: key, InUseBy: []string{}})
}

func handleDeleteManagedKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeKeyError(w, http.StatusMethodNotAllowed, "Phương thức không được hỗ trợ")
		return
	}
	id := r.URL.Query().Get("id")
	if id == "" {
		writeKeyError(w, http.StatusBadRequest, "Thiếu key ID")
		return
	}
	keyOpsMu.Lock()
	defer keyOpsMu.Unlock()

	mu.Lock()
	servers, err := server.Load(dataPath)
	mu.Unlock()
	if err != nil {
		writeKeyError(w, http.StatusInternalServerError, "Không thể đọc danh sách server")
		return
	}
	inUseBy := make([]string, 0)
	for _, saved := range servers {
		if saved.KeyID == id {
			inUseBy = append(inUseBy, saved.Name)
		}
	}
	if len(inUseBy) > 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(struct {
			Error   string   `json:"error"`
			InUseBy []string `json:"inUseBy"`
		}{Error: "Key đang được server sử dụng; hãy thu hồi/gỡ key trước", InUseBy: inUseBy})
		return
	}
	keyMu.Lock()
	store := managedKeyStore()
	key, getErr := store.Get(id)
	if getErr != nil {
		keyMu.Unlock()
		writeKeyError(w, http.StatusNotFound, "Không tìm thấy managed key")
		return
	}
	if len(key.InstalledOn) > 0 {
		keyMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(struct {
			Error       string   `json:"error"`
			InstalledOn []string `json:"installedOn"`
		}{Error: "Public key vẫn còn được cài trên server; hãy thu hồi trước khi xóa", InstalledOn: key.InstalledOn})
		return
	}
	err = store.Delete(id)
	keyMu.Unlock()
	if err != nil {
		writeKeyError(w, http.StatusBadRequest, "Không thể xóa key")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

type serverKeyRequest struct {
	ServerName string `json:"serverName"`
	KeyID      string `json:"keyId"`
	Passphrase string `json:"passphrase"`
}

func findServer(servers []server.Server, name string) (int, bool) {
	for i := range servers {
		if servers[i].Name == name {
			return i, true
		}
	}
	return -1, false
}

func updateServerKey(serverName, expectedKeyID, newKeyID string) error {
	mu.Lock()
	defer mu.Unlock()
	servers, err := server.Load(dataPath)
	if err != nil {
		return fmt.Errorf("không thể đọc danh sách server: %w", err)
	}
	index, found := findServer(servers, serverName)
	if !found {
		return fmt.Errorf("không tìm thấy server")
	}
	if servers[index].KeyID != expectedKeyID {
		return fmt.Errorf("cấu hình key của server đã thay đổi; hãy thử lại")
	}
	servers[index].KeyID = newKeyID
	if err := server.Save(dataPath, servers); err != nil {
		return fmt.Errorf("không thể lưu cấu hình key server: %w", err)
	}
	return nil
}

func savedServerByName(name string) (server.Server, error) {
	mu.Lock()
	defer mu.Unlock()
	servers, err := server.Load(dataPath)
	if err != nil {
		return server.Server{}, fmt.Errorf("không thể đọc danh sách server: %w", err)
	}
	index, found := findServer(servers, name)
	if !found {
		return server.Server{}, fmt.Errorf("không tìm thấy server")
	}
	return servers[index], nil
}

func handleInstallManagedKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeKeyError(w, http.StatusMethodNotAllowed, "Phương thức không được hỗ trợ")
		return
	}
	handleManagedKeyInstall(w, r, false)
}

func handleAttachManagedKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeKeyError(w, http.StatusMethodNotAllowed, "Phương thức không được hỗ trợ")
		return
	}
	handleManagedKeyInstall(w, r, true)
}

func handleManagedKeyInstall(w http.ResponseWriter, r *http.Request, verifyExisting bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	var req serverKeyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ServerName == "" || req.KeyID == "" {
		writeKeyError(w, http.StatusBadRequest, "Thiếu server hoặc key ID hợp lệ")
		return
	}
	keyOpsMu.Lock()
	defer keyOpsMu.Unlock()

	saved, err := savedServerByName(req.ServerName)
	if err != nil {
		writeKeyError(w, http.StatusNotFound, err.Error())
		return
	}
	if strings.TrimSpace(saved.Host) == "" || strings.TrimSpace(saved.User) == "" {
		writeKeyError(w, http.StatusBadRequest, "Server cần có Host và User")
		return
	}
	if verifyExisting && saved.KeyID != "" && saved.KeyID != req.KeyID {
		writeKeyError(w, http.StatusConflict, "Server đang dùng managed key khác; hãy dùng chức năng cài đặt/luân chuyển")
		return
	}
	keyMu.Lock()
	store := managedKeyStore()
	targetKey, err := store.Get(req.KeyID)
	if err != nil {
		keyMu.Unlock()
		writeKeyError(w, http.StatusNotFound, "Không tìm thấy managed key")
		return
	}
	targetPath, err := store.PrivateKeyPath(req.KeyID)
	if err != nil {
		keyMu.Unlock()
		writeKeyError(w, http.StatusBadRequest, "Private key không khả dụng hoặc quyền file không an toàn")
		return
	}
	oldKey := ssh.ManagedKey{}
	oldPath := ""
	if saved.KeyID != "" && saved.KeyID != req.KeyID {
		oldKey, err = store.Get(saved.KeyID)
		if err == nil {
			oldPath, err = store.PrivateKeyPath(saved.KeyID)
			if err == nil {
				err = store.SetInstalledOn(saved.KeyID, saved.Name, true)
			}
		}
		if err != nil {
			keyMu.Unlock()
			writeKeyError(w, http.StatusBadRequest, "Managed key hiện tại của server không khả dụng")
			return
		}
	}
	keyMu.Unlock()

	authPath := saved.KeyPath
	if saved.KeyID != "" {
		authPath = oldPath
		if saved.KeyID == req.KeyID {
			authPath = targetPath
		}
	}
	if verifyExisting {
		if err := keySSH.Verify(saved.Host, saved.Port, saved.User, targetPath, req.Passphrase); err != nil {
			writeKeyError(w, http.StatusBadGateway, "Không xác thực được managed key; hãy cài public key chính xác và xác nhận host key")
			return
		}
	} else if err := keySSH.InstallAuthorizedKey(saved.Host, saved.Port, saved.User, authPath, req.Passphrase, targetKey.PublicKey); err != nil {
		writeKeyError(w, http.StatusBadGateway, "Không thể cài public key; kiểm tra key bootstrap và known_hosts")
		return
	}

	keyMu.Lock()
	err = managedKeyStore().SetInstalledOn(req.KeyID, saved.Name, true)
	keyMu.Unlock()
	if err != nil {
		rollbackPath := authPath
		if verifyExisting {
			rollbackPath = targetPath
		}
		rollbackErr := keySSH.RevokeAuthorizedKey(saved.Host, saved.Port, saved.User, rollbackPath, req.Passphrase, targetKey.PublicKey)
		if rollbackErr != nil {
			writeKeyError(w, http.StatusInternalServerError, "Key đã được cài nhưng không thể lưu trạng thái hoặc thu hồi rollback; kiểm tra authorized_keys thủ công")
			return
		}
		writeKeyError(w, http.StatusInternalServerError, "Key đã được rollback khỏi server nhưng không thể lưu trạng thái cài đặt")
		return
	}

	if saved.KeyID != req.KeyID {
		if err := updateServerKey(saved.Name, saved.KeyID, req.KeyID); err != nil {
			rollbackPath := authPath
			if verifyExisting {
				rollbackPath = targetPath
			}
			rollbackErr := keySSH.RevokeAuthorizedKey(saved.Host, saved.Port, saved.User, rollbackPath, req.Passphrase, targetKey.PublicKey)
			if rollbackErr == nil {
				keyMu.Lock()
				_ = managedKeyStore().SetInstalledOn(req.KeyID, saved.Name, false)
				keyMu.Unlock()
			}
			writeKeyError(w, http.StatusInternalServerError, "Không thể lưu key server sau khi cài đặt; hãy kiểm tra trạng thái key")
			return
		}
	}

	response := map[string]any{"success": true}
	if saved.KeyID != "" && saved.KeyID != req.KeyID {
		if err := keySSH.RevokeAuthorizedKey(saved.Host, saved.Port, saved.User, oldPath, req.Passphrase, oldKey.PublicKey); err != nil {
			response["warning"] = "Key mới đã được gắn; không thu hồi được key cũ trên server. Hãy kiểm tra known_hosts và thu hồi lại."
		} else {
			keyMu.Lock()
			err := managedKeyStore().SetInstalledOn(saved.KeyID, saved.Name, false)
			keyMu.Unlock()
			if err != nil {
				response["warning"] = "Key mới đã được gắn và key cũ đã bị thu hồi trên server, nhưng trạng thái cục bộ chưa cập nhật được."
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

func handleRevokeManagedKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeKeyError(w, http.StatusMethodNotAllowed, "Phương thức không được hỗ trợ")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	var req struct {
		ServerName string `json:"serverName"`
		KeyID      string `json:"keyId"`
		Passphrase string `json:"passphrase"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ServerName == "" {
		writeKeyError(w, http.StatusBadRequest, "Thiếu tên server hợp lệ")
		return
	}
	keyOpsMu.Lock()
	defer keyOpsMu.Unlock()

	saved, err := savedServerByName(req.ServerName)
	if err != nil {
		writeKeyError(w, http.StatusNotFound, err.Error())
		return
	}
	keyID := req.KeyID
	if keyID == "" {
		keyID = saved.KeyID
	}
	if keyID == "" {
		writeKeyError(w, http.StatusConflict, "Server chưa gắn managed key tương ứng")
		return
	}
	keyMu.Lock()
	store := managedKeyStore()
	key, err := store.Get(keyID)
	keyPath := ""
	if err == nil {
		keyPath, err = store.PrivateKeyPath(keyID)
	}
	if err == nil && saved.KeyID != keyID && !keyInstalledOn(key, saved.Name) {
		err = fmt.Errorf("key không được ghi nhận là đã cài trên server")
	}
	keyMu.Unlock()
	if err == nil {
		err = keySSH.RevokeAuthorizedKey(saved.Host, saved.Port, saved.User, keyPath, req.Passphrase, key.PublicKey)
	}
	if err != nil {
		writeKeyError(w, http.StatusBadGateway, "Không thể thu hồi public key; hãy xác nhận kết nối SSH và known_hosts")
		return
	}
	keyMu.Lock()
	err = managedKeyStore().SetInstalledOn(keyID, saved.Name, false)
	keyMu.Unlock()
	if err != nil {
		writeKeyError(w, http.StatusInternalServerError, "Public key đã bị thu hồi trên server nhưng trạng thái cục bộ chưa cập nhật được")
		return
	}
	if saved.KeyID == keyID {
		if err := updateServerKey(saved.Name, saved.KeyID, ""); err != nil {
			writeKeyError(w, http.StatusInternalServerError, "Public key đã bị thu hồi từ server nhưng chưa thể cập nhật cấu hình local")
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func main() {
	resolvePaths()

	// Ensure data directory exists
	dir := filepath.Dir(dataPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		log.Printf("Cảnh báo tạo thư mục data: %v", err)
	}

	// API Routes
	http.HandleFunc("/api/servers", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			handleGetServers(w, r)
		case http.MethodPost:
			handleAddServer(w, r)
		case http.MethodDelete:
			handleDeleteServer(w, r)
		default:
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		}
	})

	http.HandleFunc("/api/execute", handleExecute)
	http.HandleFunc("/api/test-connection", handleTestConnection)
	http.HandleFunc("/api/history", handleHistory)
	http.HandleFunc("/api/keys", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			handleGetManagedKeys(w, r)
		case http.MethodPost:
			handleCreateManagedKey(w, r)
		case http.MethodDelete:
			handleDeleteManagedKey(w, r)
		default:
			writeKeyError(w, http.StatusMethodNotAllowed, "Phương thức không được hỗ trợ")
		}
	})
	http.HandleFunc("/api/servers/key", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			handleInstallManagedKey(w, r)
		case http.MethodDelete:
			handleRevokeManagedKey(w, r)
		default:
			writeKeyError(w, http.StatusMethodNotAllowed, "Phương thức không được hỗ trợ")
		}
	})
	http.HandleFunc("/api/servers/key/attach", handleAttachManagedKey)

	// Static Web UI File Server
	fs := http.FileServer(http.Dir(webDir))
	http.Handle("/", fs)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	bindHost := os.Getenv("BIND_HOST")
	if bindHost == "" {
		bindHost = "127.0.0.1"
	}
	addr, err := listenAddress(bindHost, port)
	if err != nil {
		log.Fatal(err)
	}

	fmt.Println("==================================================")
	fmt.Println("  SSH MANAGER - WEB & API SERVER")
	fmt.Println("==================================================")
	fmt.Printf(" Server dang chay tai:\n")
	fmt.Printf("   👉 Local:   http://localhost:%s\n", port)
	fmt.Printf("   👉 Host:     %s\n", bindHost)
	fmt.Println("--------------------------------------------------")
	fmt.Println(" Nhan Ctrl+C de dung server...")
	fmt.Println("==================================================")

	if err := http.ListenAndServe(addr, requireLocalBrowserOrigin(http.DefaultServeMux)); err != nil {
		log.Fatalf("Khong the khoi dong server: %v", err)
	}
}
