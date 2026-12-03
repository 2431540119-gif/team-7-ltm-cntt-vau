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

// ManagedKey là metadata an toàn có thể trả về giao diện.
// Private key không nằm trong struct này; nó được lưu riêng dưới dạng file.
type ManagedKey struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Algorithm   string    `json:"algorithm"`
	PublicKey   string    `json:"publicKey"`
	Fingerprint string    `json:"fingerprint"`
	CreatedAt   time.Time `json:"createdAt"`
	// InstalledOn ghi lại server đã nhận public key để tránh xóa nhầm key
	// vẫn còn quyền truy cập. Đây là trạng thái do ứng dụng theo dõi.
	InstalledOn []string `json:"installedOn,omitempty"`
}

// ManagedKeyStore quản lý metadata và file private key trong một thư mục.
// Mutex bảo vệ các thao tác đọc-sửa-ghi trên metadata trong cùng process.
type ManagedKeyStore struct {
	dir string
	mu  sync.Mutex
}

// NewManagedKeyStore tạo store; thư mục được tạo và khóa quyền ở lần thao tác đầu.
func NewManagedKeyStore(dir string) *ManagedKeyStore {
	return &ManagedKeyStore{dir: dir}
}

// List trả về metadata các key, đồng thời xác thực lại kho trước khi sử dụng.
func (s *ManagedKeyStore) List() ([]ManagedKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Không đọc kho nếu thư mục có dạng không an toàn hoặc không thể siết quyền.
	if err := secureManagedKeyDirectory(s.dir); err != nil {
		return nil, err
	}
	return s.load()
}

// Create sinh cặp khóa mới, lưu private key ở backend và chỉ trả metadata/public key.
func (s *ManagedKeyStore) Create(name, algorithm, passphrase string) (ManagedKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Giới hạn tên để dữ liệu metadata luôn là một giá trị đơn giản,
	// không chứa ký tự điều khiển hoặc xuống dòng.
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

	// ID ngẫu nhiên 128-bit dùng để định danh key và tạo tên file,
	// không phải fingerprint và không chứa bí mật.
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		return ManagedKey{}, fmt.Errorf("không thể tạo ID key: %w", err)
	}
	id := hex.EncodeToString(idBytes)

	var privateKey any
	// Tạo private key bằng bộ sinh số ngẫu nhiên mật mã của Go.
	// Ed25519 gọn và nhanh; RSA dùng độ dài 3072-bit.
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
	// Comment được nhúng vào public key để nhận diện chính xác dòng
	// do SSH Manager tạo khi cài hoặc thu hồi trong authorized_keys.
	comment := "ssh-manager:" + id
	var block *pem.Block
	// Có passphrase: mã hóa private key trong file. Không có passphrase:
	// bảo vệ file bằng quyền hệ điều hành ở secureManagedKeyFile.
	if passphrase == "" {
		block, err = xssh.MarshalPrivateKey(privateKey, comment)
	} else {
		block, err = xssh.MarshalPrivateKeyWithPassphrase(privateKey, comment, []byte(passphrase))
	}
	if err != nil {
		return ManagedKey{}, fmt.Errorf("không thể mã hóa private key: %w", err)
	}

	// Public key và fingerprint không phải bí mật, nên có thể lưu metadata
	// và hiển thị cho người dùng. Fingerprint là mã nhận diện public key.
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

	// Ghi private key trước metadata để metadata không bao giờ trỏ tới file
	// chưa được tạo. Nếu cập nhật metadata lỗi, xóa file vừa tạo để rollback.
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

// Get tìm metadata theo ID sau khi kiểm tra cú pháp ID và tính hợp lệ của kho.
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

// PrivateKeyPath trả đường dẫn private key sau khi kiểm tra file và quyền truy cập.
// Hàm chỉ trả path cho backend; API không nên đưa giá trị này về frontend.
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

// Delete xóa key khỏi metadata và file. Call-site phải kiểm tra trước rằng
// key không còn được gắn với server và đã được thu hồi khỏi các máy đích.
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
	// Đổi tên file trước khi cập nhật metadata để thao tác có thể rollback
	// nếu việc ghi metadata thất bại; file .deleting không được xem là key hợp lệ.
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

// SetInstalledOn thêm hoặc bỏ tên server trong danh sách theo dõi key đã cài.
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
	// Tạo lại slice để không lưu trùng server; cờ false bỏ mọi lần xuất hiện
	// của serverName, còn cờ true chỉ thêm nếu chưa có.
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

// writePrivateKey tạo file theo kiểu độc quyền (không ghi đè file đã tồn tại),
// siết ACL/quyền ngay sau khi tạo rồi mới ghi nội dung private key.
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

// privatePath chỉ nhận ID đã được tạo/kiểm tra ở các hàm public của store.
func (s *ManagedKeyStore) privatePath(id string) string {
	return filepath.Join(s.dir, id+".key")
}

// cleanupManagedKeyFile đóng file trước khi dọn file dở dang và giữ lại cả
// lỗi ban đầu lẫn lỗi dọn dẹp để không che mất nguyên nhân.
func cleanupManagedKeyFile(file *os.File, path string, cause error) error {
	if err := file.Close(); err != nil {
		cause = fmt.Errorf("%w; không thể đóng file tạm: %v", cause, err)
	}
	return cleanupManagedKeyPath(path, cause)
}

// cleanupManagedKeyPath dọn file tạm sau khi thao tác thất bại.
func cleanupManagedKeyPath(path string, cause error) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("%w; không thể dọn file tạm: %v", cause, err)
	}
	return cause
}

// validManagedKeyID chặn path traversal: ID phải đúng 32 ký tự hex viết thường.
func validManagedKeyID(id string) bool {
	// ID có 16 byte ngẫu nhiên, được hex-encode thành đúng 32 ký tự thường.
	if len(id) != 32 || strings.ToLower(id) != id {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

// indexPath là file JSON chỉ chứa metadata và public key, không private material.
func (s *ManagedKeyStore) indexPath() string {
	return filepath.Join(s.dir, "keys.json")
}

// load đọc metadata và xác minh từng bản ghi trước khi trả cho caller.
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
		// Kiểm tra cấu trúc cơ bản trước khi dùng ID tạo path hoặc trả dữ liệu.
		if !validManagedKeyID(key.ID) || key.Name == "" || key.PublicKey == "" ||
			key.Fingerprint == "" || (key.Algorithm != "ED25519" && key.Algorithm != "RSA") {
			return nil, fmt.Errorf("danh sách key chứa metadata không hợp lệ")
		}
		canonical, err := canonicalAuthorizedKey(key.PublicKey)
		if err != nil || canonical != key.PublicKey {
			return nil, fmt.Errorf("danh sách key chứa public key không hợp lệ")
		}
		// Đảm bảo public key có comment đúng ID và fingerprint thật sự
		// tương ứng với public key, tránh metadata bị sửa lệch.
		publicKey, comment, _, _, err := xssh.ParseAuthorizedKey([]byte(key.PublicKey))
		if err != nil || comment != "ssh-manager:"+key.ID ||
			xssh.FingerprintSHA256(publicKey) != key.Fingerprint {
			return nil, fmt.Errorf("metadata public key hoặc fingerprint không khớp")
		}
	}
	return keys, nil
}

// save ghi metadata ra file tạm quyền hạn chế rồi rename để người đọc không
// thấy JSON bị ghi dở. Tên tạm ngẫu nhiên và O_EXCL tránh đụng file có sẵn.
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
	// Rename trong cùng thư mục giúp thay thế metadata như một bước nguyên tử
	// trên các filesystem thông thường.
	if err := os.Rename(tempPath, s.indexPath()); err != nil {
		return cleanupManagedKeyPath(tempPath, fmt.Errorf("không thể cập nhật danh sách key: %w", err))
	}
	return nil
}
