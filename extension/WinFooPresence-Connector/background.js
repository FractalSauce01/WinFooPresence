// Sends reports to WinFooPresence on this PC (127.0.0.1 only).
const DEFAULT_PORT = 47863;
const SITES = ["youtube", "soundcloud", "mixcloud"];

async function getSettings() {
  const s = await chrome.storage.local.get(["port", "key", "enabled"]);
  return { port: Number(s.port) || DEFAULT_PORT, key: s.key || "", enabled: s.enabled !== false };
}

async function send(path, body, override) {
  const s = override || (await getSettings());
  if (!s.key) return { ok: false, error: "No key set in the extension's options." };
  try {
    const r = await fetch(`http://127.0.0.1:${s.port}${path}`, {
      method: body ? "POST" : "GET",
      headers: { "Content-Type": "application/json", "X-WinFoo-Key": s.key },
      body: body ? JSON.stringify(body) : undefined,
    });
    if (r.status === 401) return { ok: false, error: "WinFooPresence refused the key: check that it is exactly the same as browser_key in settings.ini." };
    if (!r.ok) return { ok: false, error: `WinFooPresence answered ${r.status}.` };
    return { ok: true };
  } catch (e) {
    return { ok: false, error: "Can't reach WinFooPresence. Is it running, with browser = on in settings.ini and the same port?" };
  }
}

function clean(d) {
  const str = (v) => (typeof v === "string" ? v.slice(0, 300) : "");
  return {
    site: SITES.includes(d.site) ? d.site : "",
    url: str(d.url),
    title: str(d.title),
    artist: str(d.artist),
    artwork: str(d.artwork),
    playing: d.playing === true,
    position: Number.isFinite(d.position) && d.position >= 0 ? d.position : 0,
    duration: Number.isFinite(d.duration) && d.duration > 0 && d.duration < 86400 ? d.duration : 0,
    link: typeof d.link === "string" && d.link.startsWith("https://") ? d.link.slice(0, 300) : "",
  };
}

// "Recent activity" on the settings page: the last report per tab and what happened to it.
async function remember(tabId, data, how, found, result) {
  const { activity = {} } = await chrome.storage.session.get("activity");
  activity[tabId] = { ...data, how, found, result, time: Date.now() };
  const ids = Object.keys(activity).sort((a, b) => activity[b].time - activity[a].time).slice(0, 8);
  const keep = {};
  for (const id of ids) keep[id] = activity[id];
  await chrome.storage.session.set({ activity: keep });
}
async function forget(tabId) {
  const { activity = {} } = await chrome.storage.session.get("activity");
  delete activity[tabId];
  await chrome.storage.session.set({ activity });
}

chrome.runtime.onMessage.addListener((msg, sender, sendResponse) => {
  if (msg && msg.type === "report" && sender.tab && sender.tab.id >= 0) {
    const raw = msg.data || {};
    const data = clean(raw);
    const how = typeof raw.how === "string" ? raw.how.slice(0, 60) : "";
    const found = Number.isFinite(raw.found) ? raw.found : 0;
    getSettings().then(async (s) => {
      if (!data.site) return;
      if (!s.enabled) return remember(sender.tab.id, data, how, found, "not sent: sharing is switched off");
      const r = await send("/nowplaying", { ...data, tab: sender.tab.id }, s);
      remember(sender.tab.id, data, how, found, r.ok ? "sent to WinFooPresence" : r.error);
    });
    return false;
  }
  if (msg && msg.type === "left" && sender.tab && sender.tab.id >= 0) {
    send("/nowplaying", { tab: sender.tab.id, closed: true });
    forget(sender.tab.id);
    return false;
  }
  if (msg && msg.type === "test") {
    send("/ping", null, { port: Number(msg.port) || DEFAULT_PORT, key: msg.key || "" }).then(sendResponse);
    return true; // answer comes later
  }
  return false;
});

chrome.tabs.onRemoved.addListener((tabId) => { send("/nowplaying", { tab: tabId, closed: true }); forget(tabId); });

chrome.action.onClicked.addListener(() => chrome.runtime.openOptionsPage());

// ---- Off switch: "Share to Discord" in the icon's right-click menu ----
async function setupMenu() {
  const { enabled } = await getSettings();
  await chrome.contextMenus.removeAll();
  chrome.contextMenus.create({
    id: "share", type: "checkbox", checked: enabled,
    title: "Share to Discord", contexts: ["action"],
  });
  showState(enabled);
}

function showState(enabled) {
  chrome.action.setBadgeText({ text: enabled ? "" : "OFF" });
  chrome.action.setBadgeBackgroundColor({ color: "#c62828" });
  chrome.action.setTitle({ title: enabled
    ? "WinFooPresence Connector: sharing to Discord (right-click to switch off)"
    : "WinFooPresence Connector: OFF, nothing is shared (right-click to switch on)" });
}

async function setEnabled(enabled) {
  await chrome.storage.local.set({ enabled });
  showState(enabled);
  chrome.contextMenus.update("share", { checked: enabled });
  if (!enabled) await send("/nowplaying", { clearall: true }); // status disappears right away
}

chrome.contextMenus.onClicked.addListener((info) => {
  if (info.menuItemId === "share") setEnabled(info.checked);
});

chrome.runtime.onInstalled.addListener(async (details) => {
  await setupMenu();
  if (details.reason === "install") chrome.runtime.openOptionsPage();
});
chrome.runtime.onStartup.addListener(setupMenu);
