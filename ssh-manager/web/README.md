# Hướng Dẫn Sử Dụng Giao Diện Web (SSH Manager)

Thư mục này chứa toàn bộ mã nguồn giao diện Web Frontend của hệ thống **SSH Manager**.

---

## 1. Cấu trúc thư mục

```text
web/
├── index.html   # Cấu trúc trang Web (Danh sách server, Khung thực thi lệnh SSH, Terminal Console)
├── style.css    # Giao diện Dark-mode hiện đại, responsive
├── app.js       # Logic gọi API backend (/api/servers, /api/execute, /api/history)
└── README.md    # Tài liệu hướng dẫn này
```

---

## 2. Cách khởi động và sử dụng

### Bước 1: Khởi động Web Server (Backend Go)
Mở PowerShell hoặc Command Prompt tại thư mục `ssh-manager`:
```powershell
cd ssh-manager
go run ./cmd
```

Khi server khởi động thành công, terminal sẽ hiển thị:
```text
==================================================
  SSH MANAGER - WEB & API SERVER
==================================================
 Server dang chay tai:
   👉 http://localhost:8080
   👉 http://127.0.0.1:8080
--------------------------------------------------
 Nhan Ctrl+C de dung server...
==================================================
```

### Bước 2: Mở giao diện trên trình duyệt
Mở trình duyệt web bất kỳ (Chrome, Edge, Firefox...) và truy cập vào:
👉 **[http://localhost:8080](http://localhost:8080)**

---

## 3. Các tính năng chính trên Giao Diện Web

1. **Quản lý danh sách Server (`/api/servers`)**:
   - Bấm **+ Thêm Server** để lưu thông tin server (Tên, Host/IP, Port, Username).
   - Danh sách server được lưu tự động vào `data/servers.json`.
   - Bấm nút **Chọn** trên server bất kỳ để tự động điền Host, Port, Username vào form thực thi.
   - Bấm **Xóa** để xóa server khỏi danh sách.

2. **Thực thi lệnh SSH từ xa (`/api/execute`)**:
   - Điền thông tin kết nối SSH: Host, Port, User và private key nếu không dùng key mặc định.
   - Nhập lệnh (ví dụ: `date`, `hostname`, `whoami`, `uname -a`, `ls -la`) hoặc bấm vào các chip lệnh nhanh.
   - Bấm **Chạy Lệnh 🚀**.
   - Kết quả trả về sẽ xuất hiện ngay trên cửa sổ **Terminal Console Output**.

3. **Lịch sử thực thi (`/api/history`)**:
   - Ghi lại thời gian, server mục tiêu, câu lệnh và trạng thái (Thành công / Thất bại) của các lệnh đã chạy trong phiên.

### Xác thực bằng SSH key

- Ứng dụng dùng public-key authentication, không dùng mật khẩu SSH.
- Tạo ED25519 key trên Windows bằng `ssh-keygen -t ed25519`, sau đó cài nội dung tệp `.pub` vào `~/.ssh/authorized_keys` của user trên máy Linux.
- Private key chỉ nằm trên máy chạy backend. Khi thêm server, để trống đường dẫn để dùng `%USERPROFILE%\.ssh\id_ed25519` (hoặc `id_rsa`) mặc định, hoặc chỉ định một đường dẫn private key khác.
- Nếu private key được mã hóa, ô passphrase chỉ dùng để mở khóa private key trong request; ứng dụng không lưu passphrase.
- Trước lần kết nối đầu tiên, chạy `ssh -i "$env:USERPROFILE\.ssh\id_ed25519" <user>@<IP>` trong PowerShell để xác nhận fingerprint và thêm host vào `known_hosts`. Backend xác minh host key theo file đó.
- Backend chỉ lắng nghe trên loopback; `BIND_HOST` ngoài loopback hoặc wildcard sẽ bị từ chối. Request từ trình duyệt phải cùng origin local.
- Trong **Quản Lý SSH Key**, tạo ED25519 hoặc RSA 3072-bit ở backend, xem/copy public key và SHA256 fingerprint. Private key không được trả về API; passphrase không lưu và chỉ dùng trong request.
- Cài key tự động cần một key SSH hiện có để bootstrap. Nếu chưa có, cài public key thủ công vào `~/.ssh/authorized_keys`, sau đó chọn **Xác minh / gắn thủ công**.
- Khi thu hồi, backend chỉ loại bỏ chính xác public key do ứng dụng quản lý; key khác trong `authorized_keys` được giữ nguyên. Key không thể xóa khỏi backend khi còn được gắn hoặc ghi nhận đã cài trên server.
- Khi lệnh SSH thất bại, Terminal Console hiển thị thông báo lỗi phù hợp do backend trả về, kèm mã HTTP.
