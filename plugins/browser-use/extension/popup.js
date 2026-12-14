function render(res) {
  const pill = document.getElementById("status");
  const meta = document.getElementById("meta");
  if (!res) return;
  if (res.connected) {
    pill.textContent = "已连接";
    pill.className = "pill ok";
    meta.textContent = `已连接原生主机 ${res.hostName}\n扩展 ID: ${res.extensionId}`;
  } else {
    pill.textContent = "未连接";
    pill.className = "pill off";
    meta.textContent = `未连接到 ${res.hostName}（${res.lastError || "请先在 MyCode 设置 → 浏览器操作 中注册原生主机"}）\n扩展 ID: ${res.extensionId}`;
  }
}

chrome.runtime.sendMessage({ type: "status" }, render);
document.getElementById("reconnect").addEventListener("click", () => {
  chrome.runtime.sendMessage({ type: "reconnect" }, render);
});
