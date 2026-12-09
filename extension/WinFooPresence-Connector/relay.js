// Passes reports from the page to the extension's background part.
window.addEventListener("message", (e) => {
  if (e.source !== window || !e.data || e.data.__winfooPresence !== "report") return;
  try {
    chrome.runtime.sendMessage({ type: "report", data: e.data.data }).catch(() => {});
  } catch (_) {
    // extension was reloaded; this page needs a refresh
  }
});

// Leaving the page (closing, reloading or going to another site): forget this tab.
window.addEventListener("pagehide", () => {
  try {
    chrome.runtime.sendMessage({ type: "left" }).catch(() => {});
  } catch (_) {}
});
