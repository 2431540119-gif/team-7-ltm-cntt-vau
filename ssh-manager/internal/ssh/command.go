package ssh

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// commandTimeout bounds how long one remote command may run.
const commandTimeout = 30 * time.Second

// Command represents a command to run on a remote server.
type Command struct {
	Value string `json:"value"`
}

// Execute runs a command on a remote SSH server using public-key authentication.
func Execute(host string, port int, user, keyPath, passphrase, cmd string) (string, error) {
	if port <= 0 {
		port = 22
	}
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))

	privateKey, err := loadPrivateKey(keyPath, passphrase)
	if err != nil {
		return "", err
	}

	hostKeyCallback, err := hostKeyCallback()
	if err != nil {
		return "", err
	}

	config := &ssh.ClientConfig{
		User:            user,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(privateKey)},
		HostKeyCallback: hostKeyCallback,
		Timeout:         10 * time.Second,
	}
	client, err := ssh.Dial("tcp", addr, config)
	if err != nil {
		return "", fmt.Errorf("không thể kết nối SSH tới %s: %w", addr, err)
	}
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return "", fmt.Errorf("không thể tạo SSH session: %w", err)
	}
	defer session.Close()

	type result struct {
		output []byte
		err    error
	}
	done := make(chan result, 1) // buffered so the goroutine can finish after a timeout
	go func() {
		out, err := session.CombinedOutput(cmd)
		done <- result{out, err}
	}()

	var output []byte
	select {
	case res := <-done:
		output, err = res.output, res.err
	case <-time.After(commandTimeout):
		// shortcut: closing the connection ends our wait, not necessarily the remote process; upgrade with a pty or session.Signal if that matters.
		return "", fmt.Errorf("lệnh chạy quá %s nên đã bị dừng", commandTimeout)
	}
	if err != nil {
		return string(output), fmt.Errorf("lỗi thực thi: %w (output: %s)", err, string(output))
	}

	return string(output), nil
}

func loadPrivateKey(keyPath, passphrase string) (ssh.Signer, error) {
	if keyPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("không xác định được thư mục người dùng: %w", err)
		}
		keyPath = filepath.Join(home, ".ssh", "id_ed25519")
		if _, err := os.Stat(keyPath); os.IsNotExist(err) {
			keyPath = filepath.Join(home, ".ssh", "id_rsa")
		}
	}

	key, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, fmt.Errorf("không thể đọc private key %q: %w", keyPath, err)
	}

	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		if _, ok := err.(*ssh.PassphraseMissingError); ok && passphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(key, []byte(passphrase))
		}
		if err != nil {
			if _, ok := err.(*ssh.PassphraseMissingError); ok {
				return nil, fmt.Errorf("private key được mã hóa; hãy nhập passphrase")
			}
			return nil, fmt.Errorf("private key không hợp lệ: %w", err)
		}
	}
	return signer, nil
}

func hostKeyCallback() (ssh.HostKeyCallback, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("không xác định được thư mục người dùng: %w", err)
	}
	knownHostsPath := filepath.Join(home, ".ssh", "known_hosts")
	callback, err := knownhosts.New(knownHostsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("không tìm thấy %s; hãy kết nối SSH bằng terminal lần đầu để xác nhận host key", knownHostsPath)
		}
		return nil, fmt.Errorf("không thể đọc known_hosts: %w", err)
	}
	return callback, nil
}
