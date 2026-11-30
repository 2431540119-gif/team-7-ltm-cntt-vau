# SSH Manager

Hệ thống quản lý và thực thi lệnh SSH qua Giao diện Web (Web UI) và Backend Go.

---

## 1. Cấu trúc dự án

```text
ssh-manager/
├── cmd/
│   └── main.go              # Entrypoint khởi động HTTP Server và định tuyến API
├── data/
│   └── servers.json         # Cơ sở dữ liệu JSON lưu danh sách các SSH servers
├── internal/
│   ├── server/server.go     # Đọc/ghi cấu hình server
│   ├── ssh/command.go       # Kết nối và thực thi lệnh SSH từ xa
│   └── history/history.go   # Bộ nhớ lưu lại lịch sử lệnh thực thi
├── web/                     # Giao diện Web Frontend
│   ├── index.html
│   ├── style.css
│   ├── app.js
│   └── README.md            # Chi tiết hướng dẫn Frontend
└── go.mod                   # Quản lý module Go
```

---

## 2. Cách chạy ứng dụng

1. Mở terminal và chuyển vào thư mục `ssh-manager`:
   ```bash
   cd ssh-manager
   ```

2. Khởi chạy server:
   ```bash
   go run ./cmd
   ```

3. Mở trình duyệt web và truy cập vào:
   👉 **http://localhost:8080**

## 3. Kết nối tới SSH server

- Các địa chỉ có sẵn trong danh sách chỉ là cấu hình mẫu; chúng không tự tạo hay khởi động SSH server.
- Ứng dụng xác thực bằng SSH public key; không dùng mật khẩu SSH. Private key ở trên máy chạy ứng dụng, public key được cài trên máy đích.
- Tạo khóa trên Windows bằng PowerShell: `ssh-keygen -t ed25519`. Giữ private key (`%USERPROFILE%\.ssh\id_ed25519`) riêng tư; chỉ cài tệp `.pub` lên máy đích.
- Cài public key vào tài khoản Linux đích (lần cài ban đầu có thể cần đăng nhập SSH thủ công): thêm nội dung `id_ed25519.pub` vào `~/.ssh/authorized_keys` của đúng user.
- Đảm bảo thư mục và file phía máy Linux có quyền phù hợp: `chmod 700 ~/.ssh; chmod 600 ~/.ssh/authorized_keys`.
- Mở PowerShell và chạy `ssh -i "$env:USERPROFILE\.ssh\id_ed25519" <user>@<IP>` một lần để xác nhận fingerprint máy đích và ghi vào `known_hosts`. Không xác nhận fingerprint nếu chưa kiểm tra máy đích.
- Trong giao diện, lưu Host/IP, Port, User; để trống đường dẫn private key nếu dùng khóa mặc định, hoặc nhập đường dẫn khác nếu cần. Bấm **Kiểm tra SSH**.
- Nếu private key có passphrase, nhập passphrase để mở khóa key trong phiên hiện tại; đây không phải mật khẩu đăng nhập SSH và không được lưu vào cấu hình.
- `127.0.0.1` và các địa chỉ `127.x.x.x` trỏ về chính máy đang chạy SSH Manager, không phải máy ảo Linux. Hãy thay bằng IP thật của máy đích.
- Trên máy Linux đích, cần bật SSH server (ví dụ `sudo systemctl enable --now ssh`) và cho phép truy cập cổng SSH, thường là `22`.
- Từ Windows, kiểm tra IP/cổng trước bằng `Test-NetConnection <IP-máy-Linux> -Port 22`. Nếu `TcpTestSucceeded` là `False`, hãy kiểm tra IP và chế độ mạng máy ảo (bridge hoặc NAT kèm port forwarding) trước khi chạy lệnh.
- Backend chỉ nghe tại địa chỉ loopback (`127.0.0.1:8080` mặc định) vì giao diện chưa có đăng nhập. `BIND_HOST` chỉ chấp nhận địa chỉ IP loopback; máy chủ sẽ từ chối khởi động nếu đặt IP mạng hoặc địa chỉ wildcard. Các request trình duyệt phải cùng origin local; request cross-site hoặc hostname không phải loopback bị từ chối. Mỗi lệnh SSH bị dừng chờ sau 30 giây.
- Trước khi dùng private key, backend kiểm tra quyền file: trên Unix, group/other không được có quyền truy cập; trên Windows, file phải thuộc người dùng hiện tại và ACL không được cấp quyền cho tài khoản/nhóm khác ngoài người dùng đó, SYSTEM và Administrators.

## 4. Quản lý SSH key trong ứng dụng

- Mục **Quản Lý SSH Key** tạo ED25519 hoặc RSA 3072-bit trực tiếp ở backend. Private key được giữ trong `data/keys`, thư mục/file có quyền hạn chế; API chỉ trả public key, ID và SHA256 fingerprint.
- Có thể đặt passphrase để mã hóa private key. Passphrase chỉ được dùng trong request hiện tại, không ghi vào cấu hình, kho key hoặc log; nhập lại khi thao tác SSH. Nếu để trống, key được bảo vệ bằng quyền file/ACL của hệ điều hành.
- **Cài / luân chuyển** dùng SSH key hiện tại của server (`keyPath` cũ hoặc managed key đang gắn) để thêm public key do ứng dụng tạo vào `authorized_keys`, sau đó gắn key mới. Khi luân chuyển, ứng dụng thử gỡ chính xác key cũ; nếu không thành công sẽ báo cảnh báo.
- Nếu chưa có key bootstrap, sao chép public key vào đúng tài khoản trên máy đích rồi dùng **Xác minh / gắn thủ công**. Ứng dụng sẽ thử SSH bằng private key tương ứng trước khi gắn key với server.
- **Thu hồi khỏi server** chỉ loại bỏ dòng public key chính xác do ứng dụng quản lý; các dòng khác trong `authorized_keys` được giữ nguyên. Hãy thu hồi khỏi mọi server trước khi xóa private key khỏi backend hoặc xóa server khỏi danh sách.
- Ứng dụng tiếp tục hỗ trợ `keyPath` private key bên ngoài đã cấu hình trước đây. Key hiện tại gắn với server được lưu bằng `keyId`; đường dẫn private key không được trả xuống giao diện.
