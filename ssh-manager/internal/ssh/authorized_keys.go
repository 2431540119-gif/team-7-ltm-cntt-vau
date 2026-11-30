package ssh

import (
	"fmt"
	"strings"

	"golang.org/x/crypto/ssh"
)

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

func installAuthorizedKeyCommand(line string) string {
	quoted := shellQuote(line)
	return fmt.Sprintf(`set -eu
umask 077
dir="$HOME/.ssh"
[ ! -L "$dir" ] || exit 1
mkdir -p "$dir"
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
  status=$?
  [ "$status" -eq 1 ] || exit "$status"
fi
awk '{ print }' "$file" > "$tmp"
printf '%%s\n' %s >> "$tmp"
chmod 600 "$tmp"
mv -f "$tmp" "$file"`, quoted, quoted)
}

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
  status=$?
  [ "$status" -eq 1 ] && exit 0
  exit "$status"
fi
tmp=$(mktemp "$dir/authorized_keys.ssh-manager.XXXXXX")
trap 'rm -f "$tmp"' EXIT HUP INT TERM
awk -v key=%s '$0 != key { print }' "$file" > "$tmp"
chmod 600 "$tmp"
mv -f "$tmp" "$file"`, quoted, quoted)
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}
