package app

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestParseHotkey(t *testing.T) {
	good := []struct {
		in   string
		mods uint32
		vk   uint32
		name string
	}{
		{"ctrl+alt+n", modControl | modAlt, 'N', "Ctrl+Alt+N"},
		{" Ctrl + Alt + N ", modControl | modAlt, 'N', "Ctrl+Alt+N"},
		{"control+shift+c", modControl | modShift, 'C', "Ctrl+Shift+C"},
		{"win+alt+p", modWin | modAlt, 'P', "Win+Alt+P"},
		{"ctrl+7", modControl, '7', "Ctrl+7"},
		{"f9", 0, 0x78, "F9"},
		{"shift+f24", modShift, 0x87, "Shift+F24"},
		{"alt+pagedown", modAlt, 0x22, "Alt+PageDown"},
		{"ctrl+space", modControl, 0x20, "Ctrl+Space"},
	}
	for _, c := range good {
		hk, on, err := parseHotkey(c.in)
		if err != nil || !on || hk.Mods != c.mods || hk.VK != c.vk || hk.Name != c.name {
			t.Errorf("parseHotkey(%q) = %+v, %v, %v; want %x %x %s", c.in, hk, on, err, c.mods, c.vk, c.name)
		}
	}
	for _, off := range []string{"", "off", " OFF "} {
		if _, on, err := parseHotkey(off); on || err != nil {
			t.Errorf("parseHotkey(%q) = %v, %v; want off", off, on, err)
		}
	}
	for _, bad := range []string{"n", "shift+n", "ctrl+", "ctrl+alt", "ctrl+ctrl+n", "ctrl+n+alt",
		"ctrl+enter", "ctrl+f0", "ctrl+f25", "ctrl+f01", "super+n", "ctrl+nn", "+n"} {
		if _, on, err := parseHotkey(bad); on || err == nil {
			t.Errorf("parseHotkey(%q) should fail", bad)
		}
	}
}

func TestNPFileLine(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	stamp := func(d int64) string { return strconv.FormatInt(now.Unix()+d, 10) }
	cases := []struct {
		content string
		want    string
		ok      bool
	}{
		{"Now playing: A - B\r\n" + stamp(-3) + "\r\n", "Now playing: A - B", true},
		{"Now playing: A - B\n" + stamp(50) + "\n", "Now playing: A - B", true}, // clock difference
		{"Now playing: A - B\r\n" + stamp(-61) + "\r\n", "", false},             // out of date
		{"\r\n" + stamp(0) + "\r\n", "", false},                                 // nothing plays there
		{"Now playing: A - B\r\nxyz\r\n", "", false},
		{"Now playing: A - B", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		if got, ok := npFileLine(c.content, now); got != c.want || ok != c.ok {
			t.Errorf("npFileLine(%q) = %q, %v; want %q, %v", c.content, got, ok, c.want, c.ok)
		}
	}
	if _, ok := readNPFile(filepath.Join(t.TempDir(), "missing.txt"), now); ok {
		t.Error("a missing file should give nothing")
	}
}

func TestCopySourceLine(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	server := filepath.Join(t.TempDir(), "np-server.txt")
	os.WriteFile(server, []byte("Now playing through Winamp: Server - Song\r\n"+strconv.FormatInt(now.Unix(), 10)+"\r\n"), 0644)
	var c copySource
	info := npInfo{Source: "foobar2000", Artist: "WING", Title: "Dopamine", Album: "Dopamine", PosMs: 4000, DurMs: 128000}

	// nothing known yet: the server's line, or nothing without a server file
	if got := c.Line("", server, now); got != "Now playing through Winamp: Server - Song" {
		t.Errorf("server fallback: %q", got)
	}
	if got := c.Line("", "", now); got != "" {
		t.Errorf("nothing playing: %q", got)
	}

	// this PC plays: its line wins, with the elapsed time brought up to now
	c.Set(info, true, now.Add(-1500*time.Millisecond))
	if got := c.Line("", server, now); got != "Now playing through foobar2000: WING - Dopamine [Dopamine] - 0:05/2:08" {
		t.Errorf("this PC: %q", got)
	}
	if got := c.Line("<{artist} - >{title}", server, now); got != "WING - Dopamine" {
		t.Errorf("own format: %q", got)
	}
	// never past the end of the song
	info2 := info
	info2.PosMs = 127000
	c.Set(info2, true, now.Add(-9*time.Second))
	if got := c.Line("{elapsed}/{length}", "", now); got != "2:08/2:08" {
		t.Errorf("clamped: %q", got)
	}
	// a stale reading (poller stuck) is not trusted
	c.Set(info, true, now.Add(-time.Minute))
	if got := c.Line("", "", now); got != "" {
		t.Errorf("stale: %q", got)
	}
	// stopped here: back to the server
	c.Set(npInfo{}, false, now)
	if got := c.Line("", server, now); got != "Now playing through Winamp: Server - Song" {
		t.Errorf("stopped here: %q", got)
	}
}

func TestNPFileSong(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	stamp := strconv.FormatInt(now.Unix()-2, 10)
	cases := []struct{ content, want string }{
		{"Now playing through foobar2000: A - B [C] - 1:00\r\n" + stamp + "\r\nA - B\r\nfoobar2000\r\n", "A - B (foobar2000)"},
		{"np: B\r\n" + stamp + "\r\nB\r\nYouTube\r\n", "B (YouTube)"},
		{"np: A - B\r\n" + stamp + "\r\nA - B\r\n", "A - B"},
		{"np: A - B\r\n" + stamp + "\r\n", "np: A - B"},         // the other PC runs 1.0.0
		{"np: A - B\r\n" + stamp + "\r\n\r\n\r\n", "np: A - B"}, // no song lines
		{"\r\n" + stamp + "\r\n", ""},                           // nothing plays there
		{"np: A - B\r\n1\r\nA - B\r\nWinamp\r\n", ""},           // out of date
	}
	for _, c := range cases {
		if got := npFileSong(c.content, now); got != c.want {
			t.Errorf("npFileSong(%q) = %q; want %q", c.content, got, c.want)
		}
	}
}

func TestServerWatcher(t *testing.T) {
	path := filepath.Join(t.TempDir(), "np-server.txt")
	w := &serverWatcher{path: path}
	now := time.Now()
	if got := w.Song(now); got != "" {
		t.Fatalf("missing file: %q", got)
	}
	nw := &npWriter{path: path}
	nw.Update("np: A - B", npTrackLines(npInfo{Source: "Winamp", Artist: "A", Title: "B"}), now)
	if got := w.Song(now); got != "A - B (Winamp)" {
		t.Fatalf("got %q", got)
	}
	// overwritten by the other PC: the new song shows
	nw.Update("np: C - D, a longer line", npTrackLines(npInfo{Source: "foobar2000", Artist: "C", Title: "D"}), now.Add(time.Second))
	if got := w.Song(now.Add(time.Second)); got != "C - D (foobar2000)" {
		t.Fatalf("got %q", got)
	}
	// the other PC stopped writing: after a minute it no longer shows
	if got := w.Song(now.Add(2 * time.Minute)); got != "" {
		t.Fatalf("out of date file shown: %q", got)
	}
	os.Remove(path)
	if got := w.Song(now); got != "" {
		t.Fatalf("removed file shown: %q", got)
	}
}

func TestMenuText(t *testing.T) {
	if got := menuText("Simon & Garfunkel"); got != "Simon && Garfunkel" {
		t.Errorf("got %q", got)
	}
	long := strings.Repeat("x", 150)
	if got := []rune(menuText(long)); len(got) != 100 || got[99] != '…' {
		t.Errorf("long text: %d runes", len(got))
	}
}
