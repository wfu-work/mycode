// MyCode Browser Bridge MV3 Service Worker
// Bridges Chrome/Edge/Brave/Arc tabs to MyCode via Native Messaging Host (com.mycode.browser).

const HOST_NAME = "com.mycode.browser";
let nativePort = null;
let connected = false;
let lastError = "";
let reconnectTimer = null;

function setBadge(ok) {
  connected = ok;
  try {
    chrome.action.setBadgeText({ text: ok ? "ON" : "" });
    chrome.action.setBadgeBackgroundColor({ color: ok ? "#16A34A" : "#6B7280" });
  } catch (_) {}
}

function connectNative() {
  if (nativePort) return;
  try {
    const port = chrome.runtime.connectNative(HOST_NAME);
    nativePort = port;
    lastError = "";
    setBadge(true);

    port.onMessage.addListener((msg) => {
      handleHostCommand(msg).then((result) => {
        if (nativePort) {
          nativePort.postMessage({ id: msg.id, ok: true, result });
        }
      }).catch((err) => {
        if (nativePort) {
          nativePort.postMessage({ id: msg.id, ok: false, error: String(err && err.message ? err.message : err) });
        }
      });
    });

    port.onDisconnect.addListener(() => {
      const err = chrome.runtime.lastError;
      lastError = err ? err.message : "Disconnected";
      nativePort = null;
      setBadge(false);
      scheduleReconnect();
    });

    port.postMessage({ type: "hello", version: "1.1.0", extension_id: chrome.runtime.id });
  } catch (err) {
    lastError = String(err && err.message ? err.message : err);
    nativePort = null;
    setBadge(false);
    scheduleReconnect();
  }
}

function scheduleReconnect() {
  if (reconnectTimer) return;
  reconnectTimer = setTimeout(() => {
    reconnectTimer = null;
    connectNative();
  }, 4000);
}

async function resolveTargetTab(params) {
  if (params && params.tab_id) {
    const idNum = Number(params.tab_id);
    if (!Number.isNaN(idNum) && idNum > 0) {
      return await chrome.tabs.get(idNum);
    }
  }
  const active = await chrome.tabs.query({ active: true, currentWindow: true });
  if (active && active.length > 0) return active[0];
  const all = await chrome.tabs.query({});
  if (all && all.length > 0) return all[0];
  throw new Error("No open browser tab found");
}

async function handleHostCommand(msg) {
  const action = msg.action || "";
  const params = msg.params || {};

  switch (action) {
    case "ping":
      return { pong: true, extension_id: chrome.runtime.id };

    case "tabs": {
      const tabs = await chrome.tabs.query({});
      return {
        tabs: tabs.map((t) => ({
          id: String(t.id),
          title: t.title || "",
          url: t.url || "",
          type: "page",
          active: Boolean(t.active),
        })),
      };
    }

    case "open": {
      const created = await chrome.tabs.create({ url: params.url || "about:blank", active: true });
      return {
        tab: { id: String(created.id), title: created.title || "", url: created.url || params.url || "", type: "page" },
      };
    }

    case "navigate": {
      const tab = await resolveTargetTab(params);
      const updated = await chrome.tabs.update(tab.id, { url: params.url });
      return { tab_id: String(updated.id), url: params.url };
    }

    case "screenshot": {
      const tab = await resolveTargetTab(params);
      const dataUrl = await chrome.tabs.captureVisibleTab(tab.windowId, { format: "png" });
      return { data_url: dataUrl };
    }

    case "snapshot": {
      const tab = await resolveTargetTab(params);
      const [{ result }] = await chrome.scripting.executeScript({
        target: { tabId: tab.id },
        func: () => {
          const sel = 'a,button,input,textarea,select,[role="button"],[role="link"],[tabindex]';
          const nodes = Array.from(document.querySelectorAll(sel));
          const elements = [];
          let idx = 1;
          for (const el of nodes) {
            const rect = el.getBoundingClientRect();
            if (rect.width <= 0 || rect.height <= 0) continue;
            el.setAttribute("data-mycode-idx", String(idx));
            elements.push({
              index: idx,
              tag: el.tagName.toLowerCase(),
              role: el.getAttribute("role") || "",
              text: (el.innerText || el.value || el.getAttribute("aria-label") || el.getAttribute("placeholder") || "").trim().slice(0, 120),
              href: el.getAttribute("href") || "",
              input: el.getAttribute("type") || "",
            });
            idx++;
            if (idx > 120) break;
          }
          return { url: location.href, title: document.title, elements };
        },
      });
      return { snapshot: result };
    }

    case "click": {
      const tab = await resolveTargetTab(params);
      const index = Number(params.index || 0);
      const [{ result }] = await chrome.scripting.executeScript({
        target: { tabId: tab.id },
        args: [index],
        func: (idx) => {
          const el = document.querySelector(`[data-mycode-idx="${idx}"]`);
          if (!el) return "not_found";
          el.click();
          return "clicked";
        },
      });
      return { status: result };
    }

    case "type": {
      const tab = await resolveTargetTab(params);
      const index = Number(params.index || 0);
      const text = String(params.text || "");
      const [{ result }] = await chrome.scripting.executeScript({
        target: { tabId: tab.id },
        args: [index, text],
        func: (idx, val) => {
          const el = document.querySelector(`[data-mycode-idx="${idx}"]`);
          if (!el) return "not_found";
          el.focus();
          el.value = val;
          el.dispatchEvent(new Event("input", { bubbles: true }));
          return "typed";
        },
      });
      return { status: result };
    }

    case "select": {
      const tab = await resolveTargetTab(params);
      const index = Number(params.index || 0);
      const value = String(params.value || "");
      const [{ result }] = await chrome.scripting.executeScript({
        target: { tabId: tab.id },
        args: [index, value],
        func: (idx, val) => {
          const el = document.querySelector(`[data-mycode-idx="${idx}"]`);
          if (!el) return "not_found";
          el.value = val;
          el.dispatchEvent(new Event("change", { bubbles: true }));
          return "selected";
        },
      });
      return { status: result };
    }

    case "scroll": {
      const tab = await resolveTargetTab(params);
      const dy = Number(params.delta_y || 500);
      const [{ result }] = await chrome.scripting.executeScript({
        target: { tabId: tab.id },
        args: [dy],
        func: (delta) => {
          window.scrollBy(0, delta);
          return String(window.scrollY);
        },
      });
      return { scroll_y: result };
    }

    case "read": {
      const tab = await resolveTargetTab(params);
      const [{ result }] = await chrome.scripting.executeScript({
        target: { tabId: tab.id },
        func: () => (document.body ? document.body.innerText.slice(0, 12000) : ""),
      });
      return { text: result };
    }

    default:
      throw new Error(`Unsupported extension action: ${action}`);
  }
}

chrome.runtime.onMessage.addListener((req, _sender, sendResponse) => {
  if (req && req.type === "status") {
    sendResponse({ connected, lastError, extensionId: chrome.runtime.id, hostName: HOST_NAME });
    return true;
  }
  if (req && req.type === "reconnect") {
    if (nativePort) {
      try { nativePort.disconnect(); } catch (_) {}
      nativePort = null;
    }
    connectNative();
    sendResponse({ connected, lastError, extensionId: chrome.runtime.id, hostName: HOST_NAME });
    return true;
  }
});

chrome.runtime.onStartup.addListener(connectNative);
chrome.runtime.onInstalled.addListener(connectNative);
connectNative();
