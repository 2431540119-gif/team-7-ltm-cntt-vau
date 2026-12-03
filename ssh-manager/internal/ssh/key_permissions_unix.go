//go:build !windows

package ssh

import (
	"fmt"
	"os"
)

// secureManagedKeyDirectory tạo kho key nếu chưa có và giới hạn quyền thư mục
// ở mức chỉ chủ sở hữu truy cập. Không chấp nhận chính thư mục là symlink.
func secureManagedKeyDirectory(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return fmt.Errorf("không thể tạo thư mục key: %w", err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("không thể kiểm tra thư mục key: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("đường dẫn lưu key phải là thư mục thật")
	}
	if err := os.Chmod(path, 0700); err != nil {
		return fmt.Errorf("không thể giới hạn quyền thư mục key: %w", err)
	}
	return nil
}

// secureManagedKeyFile siết quyền private key trước khi nội dung được ghi.
func secureManagedKeyFile(file *os.File) error {
	if err := file.Chmod(0600); err != nil {
		return fmt.Errorf("không thể giới hạn quyền private key: %w", err)
	}
	return checkPrivateKeyPermissions(file)
}

// checkPrivateKeyPermissions bảo đảm đây là file thường và group/other
// không có quyền nào trên private key.
func checkPrivateKeyPermissions(file *os.File) error {
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("không thể kiểm tra file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("private key phải là file thông thường")
	}
	// Bit 0077 đại diện toàn bộ quyền của group và other:
	// ví dụ 0600 được chấp nhận, còn 0640 hoặc 0644 bị từ chối.
	if permissions := info.Mode().Perm(); permissions&0077 != 0 {
		return fmt.Errorf("private key đang cho phép group/other truy cập (%04o); hãy đặt quyền 0600 hoặc chặt hơn", permissions)
	}
	return nil
}
