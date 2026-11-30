package ssh

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	xssh "golang.org/x/crypto/ssh"
)

type ManagedKey struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Algorithm   string    `json:"algorithm"`
	PublicKey   string    `json:"publicKey"`
	Fingerprint string    `json:"fingerprint"`
	CreatedAt   time.Time `json:"createdAt"`
	InstalledOn []string  `json:"installedOn,omitempty"`
}

type ManagedKeyStore struct {
	dir string
	mu  sync.Mutex
}

func NewManagedKeyStore(dir string) *ManagedKeyStore {
	return &ManagedKeyStore{dir: dir}
}

func (s *ManagedKeyStore) List() ([]ManagedKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := secureManagedKeyDirectory(s.dir); err != nil {
		return nil, err
	}
	return s.load()
}

func (s *ManagedKeyStore) Create(name, algorithm, passphrase string) (ManagedKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	name = strings.TrimSpace(name)
	if name == "" || len(name) > 120 || strings.ContainsAny(name, "\r\n\x00") {
		return ManagedKey{}, fmt.Errorf("tên key không hợp lệ")
	}
	if len(passphrase) > 4096 {
		return ManagedKey{}, fmt.Errorf("passphrase vượt quá giới hạn cho phép")
	}
	if err := secureManagedKeyDirectory(s.dir); err != nil {
		return ManagedKey{}, err
	}

	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		return ManagedKey{}, fmt.Errorf("không thể tạo ID key: %w", err)
	}
	id := hex.EncodeToString(idBytes)

	var privateKey any
	switch strings.ToUpper(strings.TrimSpace(algorithm)) {
	case "ED25519":
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return ManagedKey{}, fmt.Errorf("không thể tạo ED25519 key: %w", err)
		}
		privateKey = key
		algorithm = "ED25519"
	case "RSA":
		key, err := rsa.GenerateKey(rand.Reader, 3072)
		if err != nil {
			return ManagedKey{}, fmt.Errorf("không thể tạo RSA key: %w", err)
		}
		privateKey = key
		algorithm = "RSA"
	default:
		return ManagedKey{}, fmt.Errorf("thuật toán chỉ hỗ trợ ED25519 hoặc RSA")
	}

	signer, err := xssh.NewSignerFromKey(privateKey)
	if err != nil {
		return ManagedKey{}, fmt.Errorf("không thể tạo signer: %w", err)
	}
	comment := "ssh-manager:" + id
	var block *pem.Block
	if passphrase == "" {
		block, err = xssh.MarshalPrivateKey(privateKey, comment)
	} else {
		block, err = xssh.MarshalPrivateKeyWithPassphrase(privateKey, comment, []byte(passphrase))
	}
	if err != nil {
		return ManagedKey{}, fmt.Errorf("không thể mã hóa private key: %w", err)
	}

	publicKey := strings.TrimSpace(string(xssh.MarshalAuthorizedKey(signer.PublicKey()))) + " " + comment
	record := ManagedKey{
		ID:          id,
		Name:        name,
		Algorithm:   algorithm,
		PublicKey:   publicKey,
		Fingerprint: xssh.FingerprintSHA256(signer.PublicKey()),
		CreatedAt:   time.Now().UTC(),
	}
	if err := s.writePrivateKey(id, pem.EncodeToMemory(block)); err != nil {
		return ManagedKey{}, err
	}

	keys, err := s.load()
	if err != nil {
		return ManagedKey{}, cleanupManagedKeyPath(s.privatePath(id), err)
	}
	keys = append(keys, record)
	if err := s.save(keys); err != nil {
		return ManagedKey{}, cleanupManagedKeyPath(s.privatePath(id), err)
	}
	return record, nil
}

func (s *ManagedKeyStore) Get(id string) (ManagedKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validManagedKeyID(id) {
		return ManagedKey{}, os.ErrNotExist
	}
	if err := secureManagedKeyDirectory(s.dir); err != nil {
		return ManagedKey{}, err
	}
	keys, err := s.load()
	if err != nil {
		return ManagedKey{}, err
	}
	for _, key := range keys {
		if key.ID == id {
			return key, nil
		}
	}
	return ManagedKey{}, os.ErrNotExist
}

func (s *ManagedKeyStore) PrivateKeyPath(id string) (string, error) {
	key, err := s.Get(id)
	if err != nil {
		return "", err
	}
	path := s.privatePath(key.ID)
	file, err := openPrivateKeyFile(path)
	if err != nil {
		return "", fmt.Errorf("private key trong kho không khả dụng: %w", err)
	}
	defer file.Close()
	if err := checkPrivateKeyPermissions(file); err != nil {
		return "", fmt.Errorf("quyền private key trong kho không an toàn: %w", err)
	}
	return path, nil
}

func (s *ManagedKeyStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validManagedKeyID(id) {
		return os.ErrNotExist
	}
	if err := secureManagedKeyDirectory(s.dir); err != nil {
		return err
	}
	keys, err := s.load()
	if err != nil {
		return err
	}
	index := -1
	for i, key := range keys {
		if key.ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return os.ErrNotExist
	}
	tombstone := s.privatePath(id) + ".deleting"
	if _, err := os.Lstat(tombstone); err == nil {
		return fmt.Errorf("đã tồn tại file xóa dở cho key")
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("không thể kiểm tra file private key: %w", err)
	}
	if err := os.Rename(s.privatePath(id), tombstone); err != nil {
		return fmt.Errorf("không thể chuyển private key vào trạng thái xóa: %w", err)
	}
	keys = append(keys[:index], keys[index+1:]...)
	if err := s.save(keys); err != nil {
		if restoreErr := os.Rename(tombstone, s.privatePath(id)); restoreErr != nil {
			return fmt.Errorf("%w; khôi phục private key thất bại: %v", err, restoreErr)
		}
		return err
	}
	if err := os.Remove(tombstone); err != nil {
		return fmt.Errorf("metadata key đã bị xóa nhưng không thể dọn private key: %w", err)
	}
	return nil
}

func (s *ManagedKeyStore) SetInstalledOn(id, serverName string, installed bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validManagedKeyID(id) {
		return os.ErrNotExist
	}
	if err := secureManagedKeyDirectory(s.dir); err != nil {
		return err
	}
	keys, err := s.load()
	if err != nil {
		return err
	}
	index := -1
	for i := range keys {
		if keys[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return os.ErrNotExist
	}
	installedOn := keys[index].InstalledOn[:0]
	found := false
	for _, name := range keys[index].InstalledOn {
		if name == serverName {
			found = true
			if !installed {
				continue
			}
		}
		installedOn = append(installedOn, name)
	}
	if installed && !found {
		installedOn = append(installedOn, serverName)
	}
	keys[index].InstalledOn = installedOn
	return s.save(keys)
}

func (s *ManagedKeyStore) writePrivateKey(id string, data []byte) error {
	path := s.privatePath(id)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("không thể tạo private key trong backend: %w", err)
	}
	if err := secureManagedKeyFile(file); err != nil {
		return cleanupManagedKeyFile(file, path, err)
	}
	if _, err := file.Write(data); err != nil {
		return cleanupManagedKeyFile(file, path, fmt.Errorf("không thể lưu private key trong backend: %w", err))
	}
	if err := file.Sync(); err != nil {
		return cleanupManagedKeyFile(file, path, fmt.Errorf("không thể đồng bộ private key xuống đĩa: %w", err))
	}
	if err := file.Close(); err != nil {
		return cleanupManagedKeyPath(path, fmt.Errorf("không thể đóng private key: %w", err))
	}
	return nil
}

func (s *ManagedKeyStore) privatePath(id string) string {
	return filepath.Join(s.dir, id+".key")
}

func cleanupManagedKeyFile(file *os.File, path string, cause error) error {
	if err := file.Close(); err != nil {
		cause = fmt.Errorf("%w; không thể đóng file tạm: %v", cause, err)
	}
	return cleanupManagedKeyPath(path, cause)
}

func cleanupManagedKeyPath(path string, cause error) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("%w; không thể dọn file tạm: %v", cause, err)
	}
	return cause
}

func validManagedKeyID(id string) bool {
	if len(id) != 32 || strings.ToLower(id) != id {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func (s *ManagedKeyStore) indexPath() string {
	return filepath.Join(s.dir, "keys.json")
}

func (s *ManagedKeyStore) load() ([]ManagedKey, error) {
	data, err := os.ReadFile(s.indexPath())
	if os.IsNotExist(err) {
		return []ManagedKey{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("không thể đọc danh sách key: %w", err)
	}
	var keys []ManagedKey
	if err := json.Unmarshal(data, &keys); err != nil {
		return nil, fmt.Errorf("danh sách key không hợp lệ: %w", err)
	}
	if keys == nil {
		return []ManagedKey{}, nil
	}
	for _, key := range keys {
		if !validManagedKeyID(key.ID) || key.Name == "" || key.PublicKey == "" ||
			key.Fingerprint == "" || (key.Algorithm != "ED25519" && key.Algorithm != "RSA") {
			return nil, fmt.Errorf("danh sách key chứa metadata không hợp lệ")
		}
		canonical, err := canonicalAuthorizedKey(key.PublicKey)
		if err != nil || canonical != key.PublicKey {
			return nil, fmt.Errorf("danh sách key chứa public key không hợp lệ")
		}
		publicKey, comment, _, _, err := xssh.ParseAuthorizedKey([]byte(key.PublicKey))
		if err != nil || comment != "ssh-manager:"+key.ID ||
			xssh.FingerprintSHA256(publicKey) != key.Fingerprint {
			return nil, fmt.Errorf("metadata public key hoặc fingerprint không khớp")
		}
	}
	return keys, nil
}

func (s *ManagedKeyStore) save(keys []ManagedKey) error {
	data, err := json.MarshalIndent(keys, "", "  ")
	if err != nil {
		return fmt.Errorf("không thể mã hóa danh sách key: %w", err)
	}
	tempID := make([]byte, 8)
	if _, err := rand.Read(tempID); err != nil {
		return fmt.Errorf("không thể tạo tên file tạm: %w", err)
	}
	tempPath := s.indexPath() + "." + hex.EncodeToString(tempID) + ".tmp"
	file, err := os.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("không thể tạo danh sách key tạm: %w", err)
	}
	if err := secureManagedKeyFile(file); err != nil {
		return cleanupManagedKeyFile(file, tempPath, err)
	}
	if _, err := file.Write(data); err != nil {
		return cleanupManagedKeyFile(file, tempPath, fmt.Errorf("không thể ghi danh sách key: %w", err))
	}
	if err := file.Sync(); err != nil {
		return cleanupManagedKeyFile(file, tempPath, fmt.Errorf("không thể đồng bộ danh sách key: %w", err))
	}
	if err := file.Close(); err != nil {
		return cleanupManagedKeyPath(tempPath, fmt.Errorf("không thể đóng danh sách key: %w", err))
	}
	if err := os.Rename(tempPath, s.indexPath()); err != nil {
		return cleanupManagedKeyPath(tempPath, fmt.Errorf("không thể cập nhật danh sách key: %w", err))
	}
	return nil
}
