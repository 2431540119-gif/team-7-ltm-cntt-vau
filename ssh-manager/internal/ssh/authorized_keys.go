package ssh

import (
	"fmt"
	"strings"

	"golang.org/x/crypto/ssh"
)

// InstallAuthorizedKey kiểm tra public key rồi cài đúng một dòng lên tài khoản
// từ xa bằng phiên SSH đã xác minh host key.
func InstallAuthorizedKey(host string, port int, user, authKeyPath, passphrase, publicKey string) error {
	line, err := canonicalAuthorizedKey(publicKey)
	if err != nil {
		return err
	}
	command := installAuthorizedKeyCommand(line)
	if _, err := Execute(host, port, user, authKeyPath, passphrase, command); err != nil {
		return fmt.Errorf("không thể cài public key lên server: %w", err)
	}
	return nil
}

// RevokeAuthorizedKey gỡ public key đã biết khỏi tài khoản từ xa, không thay
// thế toàn bộ danh sách key bằng dữ liệu mới.
func RevokeAuthorizedKey(host string, port int, user, authKeyPath, passphrase, publicKey string) error {
	line, err := canonicalAuthorizedKey(publicKey)
	if err != nil {
		return err
	}
	command := revokeAuthorizedKeyCommand(line)
	if _, err := Execute(host, port, user, authKeyPath, passphrase, command); err != nil {
		return fmt.Errorf("không thể thu hồi public key khỏi server: %w", err)
	}
	return nil
}

// canonicalAuthorizedKey chỉ nhận một dòng authorized_keys chuẩn, không có
// options hoặc dữ liệu thừa. Giá trị này sẽ được đưa vào lệnh shell từ xa.
func canonicalAuthorizedKey(line string) (string, error) {
	if strings.ContainsAny(line, "\r\n\x00") {
		return "", fmt.Errorf("public key không hợp lệ")
	}
	key, comment, options, rest, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil || len(options) != 0 || strings.TrimSpace(string(rest)) != "" {
		return "", fmt.Errorf("public key không hợp lệ")
	}
	canonical := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	if comment != "" {
		canonical += " " + comment
	}
	if canonical != line {
		return "", fmt.Errorf("public key phải là một dòng OpenSSH hợp lệ")
	}
	return line, nil
}

// installAuthorizedKeyCommand tạo script POSIX chạy trên máy đích. Script
// từ chối symlink, giới hạn quyền file và giữ các dòng key hiện có.
func installAuthorizedKeyCommand(line string) string {
	quoted := shellQuote(line)
	return fmt.Sprintf(`set -eu
umask 077
dir="$HOME/.ssh"
[ ! -L "$dir" ] || exit 1
mkdir -p "$dir"
# Thư mục SSH và file authorized_keys chỉ đọc được bởi tài khoản đích.
chmod 700 "$dir"
file="$dir/authorized_keys"
[ ! -L "$file" ] || exit 1
touch "$file"
[ -f "$file" ] || exit 1
tmp=$(mktemp "$dir/authorized_keys.ssh-manager.XXXXXX")
trap 'rm -f "$tmp"' EXIT HUP INT TERM
if grep -Fqx %s "$file"; then
  exit 0
else
  # grep trả mã 1 nếu không tìm thấy; lỗi khác phải dừng vì có thể là lỗi đọc.
  status=$?
  [ "$status" -eq 1 ] || exit "$status"
fi
# Giữ nguyên tất cả dòng cũ trước khi thêm key mới.
awk '{ print }' "$file" > "$tmp"
printf '%%s\n' %s >> "$tmp"
chmod 600 "$tmp"
mv -f "$tmp" "$file"`, quoted, quoted)
}

// revokeAuthorizedKeyCommand tạo script chỉ xóa dòng khớp hoàn toàn với key.
func revokeAuthorizedKeyCommand(line string) string {
	quoted := shellQuote(line)
	return fmt.Sprintf(`set -eu
dir="$HOME/.ssh"
file="$dir/authorized_keys"
[ ! -L "$dir" ] || exit 1
[ ! -L "$file" ] || exit 1
[ -f "$file" ] || exit 0
if grep -Fqx %s "$file"; then
  :
else
  # Không tìm thấy key nghĩa là đã thu hồi rồi; lỗi grep khác vẫn thất bại.
  status=$?
  [ "$status" -eq 1 ] && exit 0
  exit "$status"
fi
tmp=$(mktemp "$dir/authorized_keys.ssh-manager.XXXXXX")
trap 'rm -f "$tmp"' EXIT HUP INT TERM
# So sánh toàn dòng để chỉ xóa đúng key, không ảnh hưởng key khác.
awk -v key=%s '$0 != key { print }' "$file" > "$tmp"
chmod 600 "$tmp"
mv -f "$tmp" "$file"`, quoted, quoted)
}

// shellQuote escape chuỗi theo quy tắc nháy đơn POSIX trước khi ghép vào lệnh.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}
