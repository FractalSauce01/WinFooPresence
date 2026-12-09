// Runs inside the YouTube / SoundCloud / Mixcloud page and reports what is playing.
// It only reads; it never changes anything on the page.
(() => {
  if (window.__winfooPresence) return;
  window.__winfooPresence = true;

  const host = location.hostname;
  const SITE = host.endsWith("youtube.com") ? "youtube"
    : host.endsWith("soundcloud.com") ? "soundcloud"
    : host.endsWith("mixcloud.com") ? "mixcloud" : "";
  if (!SITE) return;

  // Keep track of every audio/video element, including ones that are not on the page
  // (SoundCloud plays through an Audio object that is never added to the page).
  const media = new Set();
  let lastPlayed = null;
  const EVENTS = ["play", "playing", "pause", "ended", "seeked", "emptied"];

  function watch(el) {
    if (!el || media.has(el)) return;
    media.add(el);
    for (const ev of EVENTS) el.addEventListener(ev, onMediaEvent);
  }
  function onMediaEvent(e) {
    if (e.type === "play" || e.type === "playing") lastPlayed = e.target;
    report(true);
  }

  const originalPlay = HTMLMediaElement.prototype.play;
  HTMLMediaElement.prototype.play = function (...args) {
    watch(this);
    lastPlayed = this;
    return originalPlay.apply(this, args);
  };
  // Elements on the page (media events don't bubble, but they can be caught on the way down).
  document.addEventListener("play", (e) => {
    if (e.target instanceof HTMLMediaElement) { watch(e.target); lastPlayed = e.target; report(true); }
  }, true);

  function isPlaying(el) {
    return !!el && !el.paused && !el.ended && el.readyState > 2;
  }
  function currentMedia() {
    if (isPlaying(lastPlayed)) return lastPlayed;
    for (const el of media) if (isPlaying(el)) return el;
    for (const el of document.querySelectorAll("video, audio")) {
      watch(el);
      if (isPlaying(el)) return el;
    }
    return null;
  }

  function isYouTubeAd() {
    return SITE === "youtube" && !!document.querySelector(".html5-video-player.ad-showing");
  }

  // The biggest https artwork the site gives the browser's media controls.
  function pickArtwork(md) {
    let best = "", bestSize = -1;
    for (const a of (md && md.artwork) || []) {
      if (!a || typeof a.src !== "string" || !a.src.startsWith("https://")) continue;
      let size = 0;
      const m = /(\d+)x(\d+)/.exec(a.sizes || "");
      if (m) size = Number(m[1]) * Number(m[2]);
      if (size >= bestSize) { best = a.src; bestSize = size; }
    }
    return best.length <= 256 ? best : "";
  }

  function cleanTitle(t) {
    return (t || "")
      .replace(/^\(\d+\)\s*/, "")                 // "(3) " unread count
      .replace(/\s*-\s*YouTube$/, "")
      .replace(/\s*\|\s*Free Listening on SoundCloud$/i, "")
      .replace(/\s*\|\s*Listen on SoundCloud$/i, "")
      .replace(/\s*\|\s*Mixcloud$/i, "")
      .trim();
  }

  // "1:23" or "1:02:03" -> seconds
  function parseClock(t) {
    const parts = String(t || "").trim().split(":").map((x) => Number(x));
    if (!parts.length || parts.some((x) => !isFinite(x) || String(x) === "NaN")) return null;
    return parts.reduce((a, b) => a * 60 + b, 0);
  }

  // Backup for SoundCloud: read its own player bar (play button, time, title).
  function soundCloudBar() {
    if (SITE !== "soundcloud") return null;
    const btn = document.querySelector(".playControls .playControl") || document.querySelector(".playControl");
    if (!btn) return null;
    const passed = document.querySelector('.playbackTimeline__timePassed span[aria-hidden="true"]') ||
      document.querySelector(".playbackTimeline__timePassed span:last-child");
    const total = document.querySelector('.playbackTimeline__duration span[aria-hidden="true"]') ||
      document.querySelector(".playbackTimeline__duration span:last-child");
    const t = document.querySelector(".playbackSoundBadge__titleLink");
    const a = document.querySelector(".playbackSoundBadge__lightLink");
    return {
      playing: btn.classList.contains("playing"),
      position: passed ? parseClock(passed.textContent) : null,
      duration: total ? parseClock(total.textContent) : null,
      link: t && t.getAttribute("href") ? new URL(t.getAttribute("href"), location.origin).href : "",
      title: t ? (t.getAttribute("title") || t.textContent || "").trim() : "",
      artist: a ? (a.getAttribute("title") || a.textContent || "").trim() : "",
    };
  }

  // Backup clock when only "playing yes/no" is known: counts from when the item started.
  let clockKey = "", clockStart = 0, clockPaused = 0, clockRunning = false;
  function backupClock(key, playing) {
    const now = Date.now();
    if (key !== clockKey) { clockKey = key; clockStart = now; clockPaused = 0; clockRunning = playing; }
    if (playing && !clockRunning) { clockStart = now - clockPaused * 1000; clockRunning = true; }
    if (!playing && clockRunning) { clockPaused = (now - clockStart) / 1000; clockRunning = false; }
    return clockRunning ? (now - clockStart) / 1000 : clockPaused;
  }

  // Link to what is actually playing (you may be browsing another page meanwhile).
  function playingLink(bar) {
    if (SITE === "youtube") {
      try {
        const p = document.getElementById("movie_player");
        const id = p && typeof p.getVideoData === "function" && p.getVideoData().video_id;
        if (id) return "https://www.youtube.com/watch?v=" + encodeURIComponent(id);
      } catch (_) {}
    }
    if (SITE === "soundcloud" && bar && bar.link) return bar.link;
    return location.href;
  }

  function snapshot() {
    const el = currentMedia();
    const md = navigator.mediaSession && navigator.mediaSession.metadata;
    const bar = soundCloudBar();
    let title = (md && md.title) || (bar && bar.title) || cleanTitle(document.title);
    let artist = (md && md.artist) || (bar && bar.artist) || "";
    const posFrom = el || lastPlayed; // when paused, keep the paused position
    let position = posFrom && isFinite(posFrom.currentTime) ? posFrom.currentTime : 0;
    let playing = !!el, how = el ? "audio/video element" : "";

    if (!playing && bar && bar.playing) {
      playing = true; how = "SoundCloud player bar";
      if (bar.position !== null) position = bar.position;
      else position = backupClock(title + "|" + artist, true);
    }
    if (!playing && navigator.mediaSession && navigator.mediaSession.playbackState === "playing") {
      playing = true; how = "browser media controls";
      position = backupClock(title + "|" + artist, true);
    }
    if (!playing) backupClock(title + "|" + artist, false);

    let duration = 0;
    if (posFrom && isFinite(posFrom.duration) && posFrom.duration > 0) duration = posFrom.duration;
    else if (bar && bar.duration) duration = bar.duration;

    return {
      site: SITE,
      url: location.href,
      title: String(title).slice(0, 300),
      artist: String(artist).slice(0, 300),
      artwork: pickArtwork(md),
      playing,
      position: Math.max(0, Math.round(position * 10) / 10),
      duration: Math.round(duration),
      link: playingLink(bar).slice(0, 300),
      how: how || "nothing playing found",
      found: media.size + document.querySelectorAll("video, audio").length, // for the activity list
    };
  }

  let lastKey = "", lastSent = 0, lastPos = 0, lastPlaying = false;
  function report(force) {
    if (isYouTubeAd()) return; // keep showing the video, not the ad
    const s = snapshot();
    const key = JSON.stringify([s.url, s.title, s.artist, s.artwork, s.playing, s.how, s.duration, s.link]);
    const now = Date.now();
    // expected position if nothing was skipped since the last report
    const expected = lastPos + (lastPlaying ? (now - lastSent) / 1000 : 0);
    const jumped = Math.abs(s.position - expected) > 3;
    const heartbeat = s.playing && now - lastSent > 5000;
    if (!force && key === lastKey && !jumped && !heartbeat) return;
    if (!s.playing && !lastPlaying && key === lastKey) return; // nothing new while paused
    lastKey = key; lastSent = now; lastPos = s.position; lastPlaying = s.playing;
    window.postMessage({ __winfooPresence: "report", data: s }, location.origin);
  }

  setInterval(() => report(false), 2000);
})();
