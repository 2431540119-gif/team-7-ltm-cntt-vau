//go:build !windows

package ssh

import (
	"fmt"
	"os"
)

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

func secureManagedKeyFile(file *os.File) error {
	if err := file.Chmod(0600); err != nil {
		return fmt.Errorf("không thể giới hạn quyền private key: %w", err)
	}
	return checkPrivateKeyPermissions(file)
}

func checkPrivateKeyPermissions(file *os.File) error {
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("không thể kiểm tra file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("private key phải là file thông thường")
	}
	if permissions := info.Mode().Perm(); permissions&0077 != 0 {
		return fmt.Errorf("private key đang cho phép group/other truy cập (%04o); hãy đặt quyền 0600 hoặc chặt hơn", permissions)
	}
	return nil
}
