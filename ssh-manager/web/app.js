"use strict";

document.addEventListener("DOMContentLoaded", () => {
  // Elements
  const serverListEl = document.getElementById("server-list");
  const addServerFormEl = document.getElementById("add-server-form");
  const btnShowAdd = document.getElementById("btn-show-add");
  const btnCancelAdd = document.getElementById("btn-cancel-add");
  const btnSaveServer = document.getElementById("btn-save-server");

  const execForm = document.getElementById("exec-form");
  const execHost = document.getElementById("exec-host");
  const execPort = document.getElementById("exec-port");
  const execUser = document.getElementById("exec-user");
  const execKeyPassphrase = document.getElementById("exec-key-passphrase");
  const execCommand = document.getElementById("exec-command");
  const btnExec = document.getElementById("btn-exec");
  const terminalOutput = document.getElementById("terminal-output");
  const btnClearTerm = document.getElementById("btn-clear-term");

  const historyTbody = document.getElementById("history-tbody");
  const btnRefreshHistory = document.getElementById("btn-refresh-history");
  const createKeyForm = document.getElementById("create-key-form");
  const managedKeyList = document.getElementById("managed-key-list");
  const btnRefreshKeys = document.getElementById("btn-refresh-keys");

  // Saved server picks are resolved by the backend; passphrases stay in memory only.
  let selectedServerName = "";
  let savedServers = [];
  [execHost, execPort, execUser].forEach((el) =>
    el.addEventListener("input", () => {
      selectedServerName = "";
    })
  );

  // Load Servers
  async function loadServers() {
    try {
      const res = await fetch("/api/servers");
      if (!res.ok) throw new Error("Lỗi tải server");
      const servers = await res.json();
      savedServers = servers;
      renderServers(servers);
      await loadManagedKeys();
    } catch (err) {
      serverListEl.innerHTML = `<p class="empty-state text-danger">Không thể tải server: ${err.message}</p>`;
    }
  }

  function renderServers(servers) {
    savedServers = servers || [];
    if (!servers || servers.length === 0) {
      serverListEl.innerHTML = `
        <div class="empty-state">
          <p>Chưa có server nào được lưu.</p>
          <button id="btn-quick-sample" class="btn btn-secondary btn-sm" style="margin-top:0.75rem">
            + Thêm Server mẫu (test.rebex.net)
          </button>
        </div>`;
      const btnQuickSample = document.getElementById("btn-quick-sample");
      if (btnQuickSample) {
        btnQuickSample.addEventListener("click", () => {
          saveServer("Rebex SSH Test Demo", "test.rebex.net", 22, "demo", "");
        });
      }
      return;
    }

    serverListEl.innerHTML = "";
    servers.forEach((srv) => {
      const item = document.createElement("div");
      item.className = "server-item";
      item.innerHTML = `
        <div class="server-info">
          <h4>${escapeHtml(srv.name)}</h4>
          <p>${escapeHtml(srv.user ? srv.user + "@" : "")}${escapeHtml(srv.host)}:${srv.port}${srv.keyId ? '<span class="tag-saved-pass">🔐 Managed key</span>' : srv.hasKey ? '<span class="tag-saved-pass">🔑 SSH key</span>' : '<span class="tag-saved-pass">⚠️ Chưa thấy key</span>'}</p>
        </div>
        <div class="server-actions">
          <button class="btn btn-primary btn-sm btn-select-srv">Chọn</button>
          <button class="btn btn-secondary btn-sm btn-test-srv">Kiểm tra SSH</button>
          <button class="btn btn-danger btn-sm btn-delete-srv">Xóa</button>
        </div>
      `;

      item.querySelector(".btn-select-srv").addEventListener("click", () => {
        execHost.value = srv.host;
        execPort.value = srv.port;
        execUser.value = srv.user || "";
        execKeyPassphrase.value = "";
        selectedServerName = srv.name;
        
        const activeBadge = document.getElementById("active-server-badge");
        const activeName = document.getElementById("active-server-name");
        if (activeBadge && activeName) {
          activeName.textContent = srv.name;
          activeBadge.classList.remove("hidden");
        }

        execCommand.focus();
        appendTerminal(`> Đã chọn server [${srv.name}] (${srv.host}:${srv.port}) - Xác thực bằng SSH private key\n`);
      });

      item.querySelector(".btn-test-srv").addEventListener("click", async (event) => {
        execHost.value = srv.host;
        execPort.value = srv.port;
        execUser.value = srv.user || "";

        const button = event.currentTarget;
        button.disabled = true;
        button.textContent = "Đang kiểm tra...";
        appendTerminal(`\n> Kiểm tra SSH [${srv.name}] (${srv.host}:${srv.port})...\n`);
        try {
          const res = await fetch("/api/test-connection", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({
              serverName: srv.name,
              passphrase: execKeyPassphrase.value,
            }),
          });
          const body = await res.text();
          let data;
          try {
            data = JSON.parse(body);
          } catch (err) {
            throw new Error(body || `Backend trả về phản hồi không hợp lệ (HTTP ${res.status})`);
          }

          if (res.ok && data.success) {
            appendTerminal(`✅ Kết nối SSH thành công. Đăng nhập thành công với user: ${data.output}\n`);
          } else {
            appendTerminal(`❌ Không kết nối được (HTTP ${res.status}):\n${data.error || `Backend trả về lỗi HTTP ${res.status}`}\n`);
          }
        } catch (err) {
          appendTerminal(`❌ LỖI GỌI API: ${err.message}\n`);
        } finally {
          button.disabled = false;
          button.textContent = "Kiểm tra SSH";
          execKeyPassphrase.value = "";
        }
      });

      item.querySelector(".btn-delete-srv").addEventListener("click", async () => {
        if (confirm(`Bạn có chắc muốn xóa server "${srv.name}"?`)) {
          await deleteServer(srv.name);
        }
      });

      serverListEl.appendChild(item);
    });
  }

  // Add / Save Server
  btnShowAdd.addEventListener("click", () => {
    addServerFormEl.classList.toggle("hidden");
  });
  btnCancelAdd.addEventListener("click", () => {
    addServerFormEl.classList.add("hidden");
  });

  btnSaveServer.addEventListener("click", async () => {
    const name = document.getElementById("server-name").value.trim();
    const host = document.getElementById("server-host").value.trim();
    const port = parseInt(document.getElementById("server-port").value, 10) || 22;
    const user = document.getElementById("server-user").value.trim();
    const keyPath = document.getElementById("server-key").value.trim();

    if (!host) {
      alert("Vui lòng nhập Host / IP!");
      return;
    }

    const saved = await saveServer(name || `${host}:${port}`, host, port, user, keyPath);
    if (saved) {
      document.getElementById("server-name").value = "";
      document.getElementById("server-host").value = "";
      document.getElementById("server-user").value = "";
      document.getElementById("server-key").value = "";
      addServerFormEl.classList.add("hidden");
    }
  });

  async function saveServer(name, host, port, user, keyPath = "") {
    try {
      const res = await fetch("/api/servers", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name, host, port, user, keyPath }),
      });
      if (!res.ok) throw new Error(await responseError(res, "Lỗi khi lưu server"));
      const updated = await res.json();
      renderServers(updated);
      await loadManagedKeys();
      return true;
    } catch (err) {
      alert("Lỗi: " + err.message);
      return false;
    }
  }

  async function responseError(res, fallback) {
    const body = await res.text();
    try {
      const data = JSON.parse(body);
      if (data.error) return data.error;
    } catch (err) {
      if (!body) return `${fallback} (HTTP ${res.status})`;
    }
    return body || `${fallback} (HTTP ${res.status})`;
  }

  async function deleteServer(name) {
    try {
      const res = await fetch(`/api/servers?name=${encodeURIComponent(name)}`, {
        method: "DELETE",
      });
      if (!res.ok) throw new Error(await responseError(res, "Lỗi khi xóa server"));
      const updated = await res.json();
      renderServers(updated);
      await loadManagedKeys();
    } catch (err) {
      alert("Lỗi: " + err.message);
    }
  }

  // Execute Command
  execForm.addEventListener("submit", async (e) => {
    e.preventDefault();

    const host = execHost.value.trim();
    const port = parseInt(execPort.value, 10) || 22;
    const user = execUser.value.trim();
    const passphrase = execKeyPassphrase.value;
    const command = execCommand.value.trim();

    if (!host || !user || !command) {
      appendTerminal("❌ LỖI: Vui lòng nhập Host, User và Lệnh thực thi.\n");
      return;
    }
    btnExec.disabled = true;
    btnExec.textContent = "Đang chạy...";
    appendTerminal(`\n$ [${user}@${host}:${port}] ${command}\n⏳ Đang kết nối SSH và thực thi lệnh...\n`);

    try {
      const res = await fetch("/api/execute", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ host, port, user, passphrase, command, serverName: selectedServerName }),
      });

      const body = await res.text();
      let data;
      try {
        data = JSON.parse(body);
      } catch (err) {
        throw new Error(body || `Backend trả về phản hồi không hợp lệ (HTTP ${res.status})`);
      }

      if (res.ok && data.success) {
        appendTerminal(data.output || "(Lệnh thực thi thành công không có output)\n");
      } else {
        appendTerminal(`❌ LỖI (HTTP ${res.status}):\n${data.error || `Backend trả về lỗi HTTP ${res.status}`}\n`);
      }
    } catch (err) {
      appendTerminal(`❌ LỖI GỌI API: ${err.message}\n`);
    } finally {
      btnExec.disabled = false;
      btnExec.textContent = "Chạy Lệnh 🚀";
      execKeyPassphrase.value = "";
      loadHistory();
    }
  });

  createKeyForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    const name = document.getElementById("key-name").value.trim();
    const algorithm = document.getElementById("key-algorithm").value;
    const passphrase = document.getElementById("key-create-passphrase").value;
    const button = document.getElementById("btn-create-key");
    button.disabled = true;
    button.textContent = "Đang tạo...";
    try {
      const res = await fetch("/api/keys", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name, algorithm, passphrase }),
      });
      if (!res.ok) throw new Error(await responseError(res, "Không thể tạo key"));
      document.getElementById("key-name").value = "";
      await loadManagedKeys();
    } catch (err) {
      alert("Lỗi tạo key: " + err.message);
    } finally {
      document.getElementById("key-create-passphrase").value = "";
      button.disabled = false;
      button.textContent = "Tạo SSH Key";
    }
  });

  async function loadManagedKeys() {
    try {
      const res = await fetch("/api/keys");
      if (!res.ok) throw new Error(await responseError(res, "Không thể tải key"));
      renderManagedKeys(await res.json());
    } catch (err) {
      managedKeyList.textContent = `Không thể tải key: ${err.message}`;
    }
  }

  function renderManagedKeys(keys) {
    managedKeyList.replaceChildren();
    if (!keys || keys.length === 0) {
      managedKeyList.innerHTML = '<p class="empty-state">Chưa có key do ứng dụng quản lý.</p>';
      return;
    }

    keys.forEach((key) => {
      const item = document.createElement("article");
      item.className = "managed-key-item";
      const inUse = key.inUseBy || [];
      const installed = key.installedOn || [];
      item.innerHTML = `
        <div class="managed-key-header">
          <h3>${escapeHtml(key.name)} <span class="managed-key-meta">(${escapeHtml(key.algorithm)})</span></h3>
          <span class="managed-key-meta">${inUse.length ? `Đang gắn: ${escapeHtml(inUse.join(", "))}` : "Chưa gắn server"}</span>
        </div>
        <p class="managed-key-meta">SHA256 fingerprint: <code>${escapeHtml(key.fingerprint)}</code></p>
        <p class="managed-key-install-state">${installed.length ? `Được ghi nhận đã cài: ${escapeHtml(installed.join(", "))}` : "Chưa ghi nhận cài trên server"}</p>
      `;

      const publicKey = document.createElement("textarea");
      publicKey.readOnly = true;
      publicKey.value = key.publicKey;
      publicKey.setAttribute("aria-label", `Public key ${key.name}`);
      item.appendChild(publicKey);

      const controls = document.createElement("div");
      controls.className = "managed-key-controls";
      const serverField = document.createElement("div");
      serverField.className = "form-group";
      const serverLabel = document.createElement("label");
      serverLabel.textContent = "Server";
      const serverSelect = document.createElement("select");
      serverSelect.className = "managed-key-server";
      const placeholder = document.createElement("option");
      placeholder.value = "";
      placeholder.textContent = "Chọn server";
      serverSelect.appendChild(placeholder);
      savedServers.forEach((srv) => {
        const option = document.createElement("option");
        option.value = srv.name;
        option.textContent = `${srv.name} (${srv.host}:${srv.port})`;
        serverSelect.appendChild(option);
      });
      serverField.append(serverLabel, serverSelect);

      const passphraseField = document.createElement("div");
      passphraseField.className = "form-group";
      const passphraseLabel = document.createElement("label");
      passphraseLabel.textContent = "Passphrase key bootstrap/current";
      const passphraseInput = document.createElement("input");
      passphraseInput.type = "password";
      passphraseInput.autocomplete = "off";
      passphraseInput.placeholder = "Chỉ dùng trong request";
      passphraseField.append(passphraseLabel, passphraseInput);

      const actions = document.createElement("div");
      actions.className = "managed-key-actions";
      const copyButton = document.createElement("button");
      copyButton.type = "button";
      copyButton.className = "btn btn-secondary btn-sm";
      copyButton.textContent = "Sao chép public key";
      copyButton.addEventListener("click", async () => {
        try {
          await navigator.clipboard.writeText(key.publicKey);
          setKeyStatus(item, "Đã sao chép public key.");
        } catch (err) {
          publicKey.focus();
          publicKey.select();
          setKeyStatus(item, "Hãy sao chép public key đã chọn.");
        }
      });

      const installButton = document.createElement("button");
      installButton.type = "button";
      installButton.className = "btn btn-primary btn-sm";
      installButton.textContent = "Cài / luân chuyển";
      installButton.addEventListener("click", () =>
        runManagedKeyAction(item, "/api/servers/key", "POST", key, serverSelect, passphraseInput)
      );

      const attachButton = document.createElement("button");
      attachButton.type = "button";
      attachButton.className = "btn btn-secondary btn-sm";
      attachButton.textContent = "Xác minh / gắn thủ công";
      attachButton.addEventListener("click", () =>
        runManagedKeyAction(item, "/api/servers/key/attach", "POST", key, serverSelect, passphraseInput)
      );

      const revokeButton = document.createElement("button");
      revokeButton.type = "button";
      revokeButton.className = "btn btn-danger btn-sm";
      revokeButton.textContent = "Thu hồi khỏi server";
      const updateRevokeButton = () => {
        const selected = serverSelect.value;
        revokeButton.disabled = !inUse.includes(selected) && !installed.includes(selected);
      };
      serverSelect.addEventListener("change", updateRevokeButton);
      revokeButton.addEventListener("click", () => {
        const serverName = serverSelect.value;
        if (!serverName) {
          setKeyStatus(item, "Hãy chọn server cần thu hồi key.");
          return;
        }
        if (!confirm(`Chỉ xóa public key này khỏi authorized_keys của "${serverName}"?`)) return;
        runManagedKeyAction(item, "/api/servers/key", "DELETE", key, serverSelect, passphraseInput);
      });
      updateRevokeButton();

      const deleteButton = document.createElement("button");
      deleteButton.type = "button";
      deleteButton.className = "btn btn-danger btn-sm";
      deleteButton.textContent = "Xóa key backend";
      deleteButton.disabled = inUse.length > 0 || installed.length > 0;
      deleteButton.title = deleteButton.disabled ? "Thu hồi khỏi mọi server trước khi xóa" : "";
      deleteButton.addEventListener("click", async () => {
        if (!confirm(`Xóa private key "${key.name}" khỏi backend?`)) return;
        try {
          const res = await fetch(`/api/keys?id=${encodeURIComponent(key.id)}`, { method: "DELETE" });
          if (!res.ok) throw new Error(await responseError(res, "Không thể xóa key"));
          await loadManagedKeys();
        } catch (err) {
          setKeyStatus(item, err.message);
        }
      });

      actions.append(copyButton, deleteButton);
      controls.append(serverField, passphraseField, installButton, attachButton, revokeButton);
      item.append(controls, actions);
      managedKeyList.appendChild(item);
    });
  }

  async function runManagedKeyAction(item, url, method, key, serverSelect, passphraseInput) {
    const serverName = serverSelect.value;
    if (!serverName) {
      setKeyStatus(item, "Hãy chọn server trước.");
      return;
    }
    try {
      const res = await fetch(url, {
        method,
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          serverName,
          keyId: key.id,
          passphrase: passphraseInput.value,
        }),
      });
      const body = await res.text();
      let data;
      try {
        data = JSON.parse(body);
      } catch {
        throw new Error(body || `Backend trả về lỗi HTTP ${res.status}`);
      }
      if (!res.ok) throw new Error(data.error || `Backend trả về lỗi HTTP ${res.status}`);
      setKeyStatus(item, data.warning || "Thao tác key hoàn tất.");
      await loadServers();
      await loadManagedKeys();
    } catch (err) {
      setKeyStatus(item, err.message);
    } finally {
      passphraseInput.value = "";
    }
  }

  function setKeyStatus(item, message) {
    let status = item.querySelector(".managed-key-action-status");
    if (!status) {
      status = document.createElement("p");
      status.className = "managed-key-action-status";
      item.appendChild(status);
    }
    status.textContent = message;
  }

  btnRefreshKeys.addEventListener("click", loadManagedKeys);

  // Quick Command Chips
  document.querySelectorAll(".btn-chip[data-cmd]").forEach((chip) => {
    chip.addEventListener("click", () => {
      execCommand.value = chip.dataset.cmd;
      execCommand.focus();
    });
  });

  // Terminal Helpers
  function appendTerminal(text) {
    if (terminalOutput.textContent.startsWith("$ Chờ lệnh")) {
      terminalOutput.textContent = "";
    }
    terminalOutput.textContent += text;
    terminalOutput.scrollTop = terminalOutput.scrollHeight;
  }

  btnClearTerm.addEventListener("click", () => {
    terminalOutput.textContent = "$ Sẵn sàng.\n";
  });

  // History
  async function loadHistory() {
    try {
      const res = await fetch("/api/history");
      if (!res.ok) return;
      const history = await res.json();
      renderHistory(history);
    } catch (err) {
      console.warn("Lỗi tải lịch sử:", err);
    }
  }

  function renderHistory(history) {
    if (!history || history.length === 0) {
      historyTbody.innerHTML = `<tr><td colspan="4" class="text-center text-muted">Chưa có lệnh nào được chạy trong phiên này.</td></tr>`;
      return;
    }

    historyTbody.innerHTML = "";
    history.forEach((h) => {
      const timeStr = new Date(h.timestamp).toLocaleTimeString();
      const tr = document.createElement("tr");
      tr.innerHTML = `
        <td>${timeStr}</td>
        <td><code>${escapeHtml(h.server)}</code></td>
        <td><code>${escapeHtml(h.command)}</code></td>
        <td>
          <span class="badge-status ${h.success ? "success" : "error"}">
            ${h.success ? "Thành công" : "Thất bại"}
          </span>
        </td>
      `;
      historyTbody.appendChild(tr);
    });
  }

  btnRefreshHistory.addEventListener("click", loadHistory);

  function escapeHtml(str) {
    if (!str) return "";
    return str
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;")
      .replace(/'/g, "&#039;");
  }

  // Initial load
  loadServers();
  loadHistory();
});
