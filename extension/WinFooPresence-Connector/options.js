const DEFAULT_PORT = 47863;
const $ = (id) => document.getElementById(id);

function show(text, ok) {
  const m = $("msg");
  m.textContent = text;
  m.className = ok ? "ok" : "err";
}

function values() {
  return { key: $("key").value.trim(), port: Number($("port").value) || DEFAULT_PORT };
}

function check(v) {
  if (v.key.length < 12) return "The key must be at least 12 characters.";
  if (v.port < 1024 || v.port > 65535) return "The port must be a number from 1024 to 65535.";
  return "";
}

(async () => {
  const s = await chrome.storage.local.get(["port", "key"]);
  $("key").value = s.key || "";
  $("port").value = s.port || DEFAULT_PORT;
})();

$("save").addEventListener("click", async () => {
  const v = values();
  const problem = check(v);
  if (problem) return show(problem, false);
  await chrome.storage.local.set(v);
  show("Saved.", true);
});

$("test").addEventListener("click", async () => {
  const v = values();
  const problem = check(v);
  if (problem) return show(problem, false);
  show("Testing…", true);
  const r = await chrome.runtime.sendMessage({ type: "test", key: v.key, port: v.port });
  show(r && r.ok ? "Connected to WinFooPresence. Don't forget to press Save." : (r && r.error) || "Test failed.", !!(r && r.ok));
});

// ---- Recent activity ----
const SITE_NAMES = { youtube: "YouTube", soundcloud: "SoundCloud", mixcloud: "Mixcloud" };
function fmtTime(sec) {
  sec = Math.floor(sec || 0);
  const h = Math.floor(sec / 3600), m = Math.floor((sec % 3600) / 60), s = sec % 60;
  return (h ? h + ":" + String(m).padStart(2, "0") : m) + ":" + String(s).padStart(2, "0");
}
async function showActivity() {
  const { activity = {} } = await chrome.storage.session.get("activity");
  const box = $("activity");
  const items = Object.values(activity).sort((a, b) => b.time - a.time);
  if (!items.length) return;
  box.textContent = "";
  for (const a of items) {
    const div = document.createElement("div");
    div.className = "act";
    const b = document.createElement("b");
    b.textContent = `${SITE_NAMES[a.site] || a.site}: ${a.artist ? a.artist + " – " : ""}${a.title || "(no title)"}`;
    const meta = document.createElement("div");
    meta.className = "meta";
    const ago = Math.round((Date.now() - a.time) / 1000);
    meta.textContent = `${a.playing ? "Playing at " + fmtTime(a.position) : "Not playing"} · found via: ${a.how} · ` +
      `audio/video elements: ${a.found} · ${ago}s ago`;
    const res = document.createElement("div");
    res.className = "meta" + (a.result && a.result.startsWith("sent") ? "" : " bad");
    res.textContent = a.result;
    div.append(b, meta, res);
    box.append(div);
  }
}
showActivity();
setInterval(showActivity, 2000);
