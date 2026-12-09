package app

// Platform-neutral foobar2000 logic: reading its window title and keeping an elapsed-time count.

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	reFoobarSuffix = regexp.MustCompile(`\s*\[foobar2000[^\]]*\]\s*$`)
	reFoobarPaused = regexp.MustCompile(`(?i)^\[paused\]\s*`)
	reFoobarRate   = regexp.MustCompile(`(?i)^(\d+)\s*(kbps|kbit/s|k)?$`)
)

// foobarInfo is what the window title tells us.
type foobarInfo struct {
	state   int
	track   Track
	album   string
	durMs   int64
	bitrate int    // kbps, 0 = unknown
	codec   string // FLAC, MP3, ...
}

// parseFoobarTitle reads a window title made with the format "%artist% - %title%",
// optionally with "[paused] " in front and " // %album%" and/or " // %length%" at the end.
// After %length% may follow " // %bitrate%" and " // %codec%" (for /np).
func parseFoobarTitle(s string) foobarInfo {
	s = strings.TrimSpace(reFoobarSuffix.ReplaceAllString(strings.TrimSpace(s), ""))
	if s == "" || strings.HasPrefix(strings.ToLower(s), "foobar2000") {
		return foobarInfo{} // stopped: foobar2000 shows "foobar2000 v2.x"
	}
	state := statePlaying
	if reFoobarPaused.MatchString(s) {
		state = statePaused
		s = reFoobarPaused.ReplaceAllString(s, "")
	}
	album, dur, rate, codec := "", int64(0), 0, ""
	if strings.HasSuffix(s, " //") {
		s += " " // an empty last field (e.g. no bitrate known)
	}
	parts := strings.Split(s, " // ")
	// %length% is the last part, or is followed by %bitrate% and/or %codec%
	for back := 1; back <= 3 && back < len(parts); back++ {
		i := len(parts) - back
		ms, ok := parseLength(parts[i])
		if !ok {
			continue
		}
		extra := parts[i+1:]
		if len(extra) > 0 {
			if m := reFoobarRate.FindStringSubmatch(strings.TrimSpace(extra[0])); m != nil {
				rate, _ = strconv.Atoi(m[1])
			}
		}
		if len(extra) > 1 {
			codec = strings.TrimSpace(extra[1])
		}
		dur, parts = ms, parts[:i]
		break
	}
	if codec == "?" {
		codec = ""
	}
	if len(parts) > 1 {
		album = strings.TrimSpace(parts[len(parts)-1])
		parts = parts[:len(parts)-1]
		if album == "?" {
			album = ""
		}
	}
	s = strings.TrimSpace(strings.Join(parts, " // "))
	t := splitArtistTitle(s)
	if t.Artist == "?" { // foobar2000 shows "?" for a missing tag
		t.Artist = ""
	}
	if t.Title == "?" {
		t.Title, t.Artist = t.Artist, ""
	}
	if t.Title == "" {
		return foobarInfo{}
	}
	return foobarInfo{state: state, track: t, album: album, durMs: dur, bitrate: rate, codec: codec}
}

// elapsedClock counts how long the current song has been playing (pauses excluded),
// starting from 0 whenever the song changes.
type elapsedClock struct {
	key      string
	playedMs int64
	lastTick time.Time
	playing  bool
}

func (c *elapsedClock) Update(now time.Time, state int, t Track) int64 {
	key := t.Key()
	switch {
	case state == 0:
		c.key, c.playedMs, c.playing = "", 0, false
	case key != c.key:
		c.key, c.playedMs = key, 0
		c.playing = state == statePlaying
	default:
		if c.playing { // was playing since the last check
			c.playedMs += now.Sub(c.lastTick).Milliseconds()
		}
		c.playing = state == statePlaying
	}
	c.lastTick = now
	return c.playedMs
}
