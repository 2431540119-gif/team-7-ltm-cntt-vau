package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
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
	mu sync.Mutex
)

func resolvePaths() {
	// If executed from repo root instead of ssh-manager directory
	if _, err := os.Stat("data"); os.IsNotExist(err) {
		if _, err := os.Stat("ssh-manager/data"); err == nil {
			dataPath = "ssh-manager/data/servers.json"
			webDir = "ssh-manager/web"
		}
	}
}

type ExecuteRequest struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	User       string `json:"user"`
	KeyPath    string `json:"keyPath"`
	Passphrase string `json:"passphrase"`
	Command    string `json:"command"`
	ServerName string `json:"serverName"`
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
}

func serverViews(servers []server.Server) []serverView {
	views := make([]serverView, len(servers))
	for i, s := range servers {
		keyPath := s.KeyPath
		if keyPath == "" {
			if home, err := os.UserHomeDir(); err == nil {
				candidate := filepath.Join(home, ".ssh", "id_ed25519")
				if _, err := os.Stat(candidate); err == nil {
					keyPath = candidate
				} else {
					candidate = filepath.Join(home, ".ssh", "id_rsa")
					if _, err := os.Stat(candidate); err == nil {
						keyPath = candidate
					}
				}
			}
		}
		_, statErr := os.Stat(keyPath)
		views[i] = serverView{
			Name: s.Name, Host: s.Host, Port: s.Port, User: s.User,
			HasKey: statErr == nil,
		}
	}
	return views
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
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(serverViews(servers))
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
	if err := server.Save(dataPath, servers); err != nil {
		http.Error(w, fmt.Sprintf("Không thể lưu server: %v", err), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(serverViews(servers))
}

func handleDeleteServer(w http.ResponseWriter, r *http.Request) {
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

	filtered := make([]server.Server, 0)
	for _, s := range servers {
		if s.Name != name {
			filtered = append(filtered, s)
		}
	}

	if err := server.Save(dataPath, filtered); err != nil {
		http.Error(w, "Lỗi lưu file", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(serverViews(filtered))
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

	// Static Web UI File Server
	fs := http.FileServer(http.Dir(webDir))
	http.Handle("/", fs)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	// Listen on all network interfaces (0.0.0.0) so other devices in the same LAN/WiFi can access.
	// Keep the unauthenticated web UI local by default; override only on trusted networks.
	bindHost := os.Getenv("BIND_HOST")
	if bindHost == "" {
		bindHost = "127.0.0.1"
	}
	addr := bindHost + ":" + port

	fmt.Println("==================================================")
	fmt.Println("  SSH MANAGER - WEB & API SERVER")
	fmt.Println("==================================================")
	fmt.Printf(" Server dang chay tai:\n")
	fmt.Printf("   👉 Local:   http://localhost:%s\n", port)
	fmt.Printf("   👉 Host:     %s\n", bindHost)
	fmt.Println("--------------------------------------------------")
	fmt.Println(" Nhan Ctrl+C de dung server...")
	fmt.Println("==================================================")

	if err := http.ListenAndServe(addr, nil); err != nil {
		log.Fatalf("Khong the khoi dong server: %v", err)
	}
}
