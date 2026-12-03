//go:build windows

package ssh

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// secureManagedKeyDirectory tạo thư mục lưu key và áp dụng DACL hạn chế.
// Lstat giúp từ chối đường dẫn cuối cùng nếu nó là symbolic link.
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
	if err := setManagedKeyACL(path, 0); err != nil {
		return fmt.Errorf("không thể giới hạn ACL thư mục key: %w", err)
	}
	return nil
}

// secureManagedKeyFile siết ACL của chính file vừa tạo qua handle,
// sau đó đọc lại ACL để xác nhận chính sách được áp dụng.
func secureManagedKeyFile(file *os.File) error {
	path, err := windows.UTF16PtrFromString(file.Name())
	if err != nil {
		return fmt.Errorf("đường dẫn private key không hợp lệ: %w", err)
	}
	handle, err := windows.CreateFile(
		path,
		windows.READ_CONTROL|windows.WRITE_DAC,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return fmt.Errorf("không thể mở ACL private key: %w", err)
	}
	defer windows.CloseHandle(handle)
	if err := setManagedKeyACL("", handle); err != nil {
		return fmt.Errorf("không thể giới hạn ACL private key: %w", err)
	}
	return checkPrivateKeyPermissions(file)
}

// setManagedKeyACL chỉ cấp toàn quyền cho user hiện tại, SYSTEM và
// Administrators. DACL được bảo vệ để quyền rộng hơn không kế thừa từ cha.
// path khác rỗng dùng API theo tên file; nếu rỗng thì dùng handle có sẵn.
func setManagedKeyACL(path string, handle windows.Handle) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("không thể xác định người dùng hiện tại: %w", err)
	}
	userSID := user.User.Sid.String()
	descriptor, err := windows.SecurityDescriptorFromString(
		fmt.Sprintf("O:%sD:P(A;;FA;;;%s)(A;;FA;;;SY)(A;;FA;;;BA)", userSID, userSID),
	)
	if err != nil {
		return fmt.Errorf("không thể tạo ACL riêng cho private key: %w", err)
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return fmt.Errorf("không thể đọc ACL private key: %w", err)
	}
	securityInfo := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION |
		windows.PROTECTED_DACL_SECURITY_INFORMATION)
	if path != "" {
		return windows.SetNamedSecurityInfo(
			path, windows.SE_FILE_OBJECT, securityInfo, nil, nil, dacl, nil,
		)
	}
	return windows.SetSecurityInfo(
		handle, windows.SE_FILE_OBJECT, securityInfo, nil, nil, dacl, nil,
	)
}

// checkPrivateKeyPermissions kiểm tra file thường, chủ sở hữu và các ACE
// cho phép trên DACL. Lỗi đọc security descriptor/ACE phải làm kiểm tra fail.
func checkPrivateKeyPermissions(file *os.File) error {
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("không thể kiểm tra file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("private key phải là file thông thường")
	}

	descriptor, err := windows.GetSecurityInfo(
		windows.Handle(file.Fd()),
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		return fmt.Errorf("không thể kiểm tra ACL: %w", err)
	}
	if descriptor == nil {
		return fmt.Errorf("không thể đọc security descriptor của private key")
	}
	owner, _, err := descriptor.Owner()
	if err != nil {
		return fmt.Errorf("không thể xác định chủ sở hữu: %w", err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("không thể xác định người dùng hiện tại: %w", err)
	}
	if owner == nil || !owner.Equals(user.User.Sid) {
		return fmt.Errorf("private key phải thuộc người dùng hiện tại")
	}

	// DACL không tồn tại đồng nghĩa không chứng minh được quyền được giới hạn.
	dacl, _, err := descriptor.DACL()
	if err != nil || dacl == nil {
		if err != nil {
			return fmt.Errorf("không thể xác định ACL: %w", err)
		}
		return fmt.Errorf("private key không có ACL giới hạn truy cập")
	}

	systemSID, err := windows.StringToSid("S-1-5-18")
	if err != nil {
		return fmt.Errorf("không thể xác định tài khoản SYSTEM: %w", err)
	}
	adminSID, err := windows.StringToSid("S-1-5-32-544")
	if err != nil {
		return fmt.Errorf("không thể xác định nhóm Administrators: %w", err)
	}
	for i := uint16(0); i < dacl.AceCount; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, uint32(i), &ace); err != nil {
			return fmt.Errorf("không thể đọc ACL: %w", err)
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			// ACE chỉ áp dụng lên đối tượng con không cấp quyền trực tiếp
			// cho file private key hiện tại.
			if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
				continue
			}
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			if !sid.Equals(user.User.Sid) && !sid.Equals(systemSID) && !sid.Equals(adminSID) {
				return fmt.Errorf("ACL cấp quyền cho người dùng hoặc nhóm khác ngoài tài khoản hiện tại, SYSTEM và Administrators")
			}
		default:
			// Không diễn giải kiểu ACE lạ theo hướng an toàn; từ chối rõ ràng.
			return fmt.Errorf("ACL chứa kiểu quyền không được hỗ trợ (%d)", ace.Header.AceType)
		}
	}
	return nil
}
