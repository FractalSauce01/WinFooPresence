package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNpLine(t *testing.T) {
	cases := []struct {
		in   npInfo
		want string
	}{
		{npInfo{Source: "foobar2000", Artist: "Globular", Title: "Self Similar", Album: "Entangled Everything", PosMs: 201000, DurMs: 465000},
			"Now playing through foobar2000: Globular - Self Similar [Entangled Everything] - 3:21/7:45"},
		{npInfo{Source: "YouTube", Artist: "Liveset Channel", Title: "Liveset @ Ozora", PosMs: 723000, DurMs: 7100000, Link: "https://www.youtube.com/watch?v=abc123"},
			"Now playing through YouTube: Liveset Channel - Liveset @ Ozora - 12:03/1:58:20 - https://www.youtube.com/watch?v=abc123"},
		{npInfo{Source: "YouTube", Title: "Live stream", PosMs: 5000},
			"Now playing through YouTube: Live stream - 0:05"},
		{npInfo{Source: "Winamp", Artist: "A\r\nB", Title: "T\x03itle", PosMs: 0},
			"Now playing through Winamp: A B - T itle - 0:00"},
		{npInfo{Source: "Winamp", Title: ""}, ""},
	}
	for _, c := range cases {
		if got := npLine(c.in); got != c.want {
			t.Errorf("\n got %q\nwant %q", got, c.want)
		}
	}
}

func TestParseLength(t *testing.T) {
	for in, want := range map[string]int64{"7:45": 465000, "1:58:20": 7100000, "0:05": 5000, " 12:00 ": 720000} {
		if got, ok := parseLength(in); !ok || got != want {
			t.Errorf("%q: %d %v", in, got, ok)
		}
	}
	for _, bad := range []string{"", "?", "Entangled Everything", "7:5", "1:60", "abc:12", "3"} {
		if _, ok := parseLength(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestCleanLink(t *testing.T) {
	cases := map[[2]string]string{
		{"https://www.youtube.com/watch?v=abc123&list=PL1&t=42s&pp=xyz", "youtube"}:    "https://www.youtube.com/watch?v=abc123",
		{"https://youtu.be/abc123", "youtube"}:                                         "https://www.youtube.com/watch?v=abc123",
		{"https://www.youtube.com/feed/subscriptions", "youtube"}:                      "",
		{"https://soundcloud.com/artist/track?si=tracking&utm_source=x", "soundcloud"}: "https://soundcloud.com/artist/track",
		{"https://www.mixcloud.com/someone/deep-mix/?play=1", "mixcloud"}:              "https://www.mixcloud.com/someone/deep-mix/",
		{"http://www.youtube.com/watch?v=abc", "youtube"}:                              "",
		{"https://evil.example/watch?v=abc", "youtube"}:                                "",
		{"https://soundcloud.com/", "soundcloud"}:                                      "",
	}
	for in, want := range cases {
		if got := cleanLink(in[0], in[1]); got != want {
			t.Errorf("%v: got %q want %q", in, got, want)
		}
	}
}

func TestNpWriter(t *testing.T) {
	dir := t.TempDir()
	w := &npWriter{path: filepath.Join(dir, "nowplaying.txt")}
	now := time.Unix(1700000000, 0)
	song := npTrackLines(npInfo{Source: "Winamp", Artist: "A", Title: "B"})
	if err := w.Update("Now playing through Winamp: A - B - 0:01", song, now); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(w.path)
	if string(b) != "Now playing through Winamp: A - B - 0:01\r\n1700000000\r\nA - B\r\nWinamp\r\n" {
		t.Fatalf("file: %q", b)
	}
	// same line soon after: not rewritten
	w.Update("Now playing through Winamp: A - B - 0:01", song, now.Add(time.Second))
	b, _ = os.ReadFile(w.path)
	if !strings.Contains(string(b), "1700000000") {
		t.Fatal("rewritten too early")
	}
	// same line after 5 s: rewritten so mIRC knows the app still runs
	w.Update("Now playing through Winamp: A - B - 0:01", song, now.Add(6*time.Second))
	b, _ = os.ReadFile(w.path)
	if !strings.Contains(string(b), "1700000006") {
		t.Fatalf("heartbeat missing: %q", b)
	}
	// nothing playing: empty first line
	w.Update("", "", now.Add(7*time.Second))
	b, _ = os.ReadFile(w.path)
	if string(b) != "\r\n1700000007\r\n" {
		t.Fatalf("empty line expected: %q", b)
	}
	if _, err := os.Stat(w.path + ".tmp"); err == nil {
		t.Fatal("temp file left behind")
	}
}

func TestMircScript(t *testing.T) {
	here := `C:\Tools\Win Foo\nowplaying.txt`
	script := `C:\Tools\Win Foo\WinFooPresence-np.mrc`
	server := `\\SERVER\Music Share\nowplaying-server.txt`

	s := mircScript("WinFooPresence", here, script, "", false)
	for _, want := range []string{
		`var %here = $wfp.np(C:\Tools\Win Foo\nowplaying.txt)`, `var %server = $null`,
		`/load -rs1 "C:\Tools\Win Foo\WinFooPresence-np.mrc"`,
		`return $read($1, n, 1)`, `$read($1, n, 2)`, // n = never evaluate the text
		`say %line`, "alias np {", "alias -l wfp.np {", "alias -l wfp.alive {",
		`if ($wfp.alive(C:\Tools\Win Foo\nowplaying.txt)) {`,
		`var %line = %here`, `if (%line == $null) { var %line = %server }`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("no server: script missing %q", want)
		}
	}
	s = mircScript("WinFooPresence", here, script, server, true)
	for _, want := range []string{
		`var %server = $wfp.np(\\SERVER\Music Share\nowplaying-server.txt)`,
		`if (($wfp.alive(C:\Tools\Win Foo\nowplaying.txt)) || ($wfp.alive(\\SERVER\Music Share\nowplaying-server.txt))) {`,
		`var %line = %server`, `if (%line == $null) { var %line = %here }`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("server first: script missing %q\n%s", want, s)
		}
	}
	for _, sc := range []string{mircScript("WinFooPresence", here, script, "", false), s} {
		if strings.Count(sc, "{") != strings.Count(sc, "}") || strings.Count(sc, "(") != strings.Count(sc, ")") {
			t.Errorf("unbalanced brackets:\n%s", sc)
		}
	}
	if !strings.Contains(s, "\r\n") {
		t.Error("needs Windows line endings")
	}
}

func TestNPFormat(t *testing.T) {
	full := "Now playing through {source}: <{artist} - >{title} [{album}] ({bitrate} kbps/{type}) - {elapsed}</{length}>< - {link}>"
	wa := npInfo{Source: "Winamp", Artist: "WING", Title: "Dopamine", Album: "Dopamine", PosMs: 4000, DurMs: 128000, Bitrate: 1411, Type: "FLAC"}
	cases := []struct {
		n      npInfo
		format string
		want   string
	}{
		{wa, full, "Now playing through Winamp: WING - Dopamine [Dopamine] (1411 kbps/FLAC) - 0:04/2:08"},
		// empty format: the standard line
		{wa, "", "Now playing through Winamp: WING - Dopamine [Dopamine] - 0:04/2:08"},
		// no album, no artist
		{npInfo{Source: "Winamp", Title: "Dopamine", PosMs: 4000, DurMs: 128000, Bitrate: 320, Type: "MP3"}, full,
			"Now playing through Winamp: Dopamine (320 kbps/MP3) - 0:04/2:08"},
		// YouTube livestream: no bitrate, type or length; a link
		{npInfo{Source: "YouTube", Artist: "A", Title: "Live", PosMs: 65000, Link: "https://www.youtube.com/watch?v=x"}, full,
			"Now playing through YouTube: A - Live - 1:05 - https://www.youtube.com/watch?v=x"},
		// nothing playing
		{npInfo{Source: "Winamp"}, full, ""},
		// unknown names and unmatched brackets are shown as typed; names ignore case
		{wa, "{Artist} {nope} ({title} [x", "WING {nope} (Dopamine [x"},
		// nested: the inner part drops, the outer stays
		{npInfo{Source: "Winamp", Title: "T", Type: "FLAC"}, "{title} ({type}< {bitrate}kbps>)", "T (FLAC)"},
		// control characters can't break the IRC line
		{npInfo{Source: "Winamp", Title: "a\r\nb"}, "{title}", "a b"},
	}
	for _, c := range cases {
		if got := npFormatLine(c.n, c.format); got != c.want {
			t.Errorf("%q:\n got %q\nwant %q", c.format, got, c.want)
		}
	}
	if u := unknownPlaceholders("{title} {Bitrate} {nope} {}"); strings.Join(u, ",") != "{nope},{}" {
		t.Errorf("unknown: %v", u)
	}
}

func TestFileType(t *testing.T) {
	for in, want := range map[string]string{
		`D:\Music\WING - Dopamine.flac`: "FLAC",
		`C:\a.b\song.mp3`:               "MP3",
		`C:\a.b\song`:                   "",
		`http://stream.example/x.mp3`:   "",
		`C:\x\weird.ex-t`:               "",
		``:                              "",
	} {
		if got := fileType(in); got != want {
			t.Errorf("fileType(%q) = %q, want %q", in, got, want)
		}
	}
}
