package app

import (
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestFrameRoundTrip(t *testing.T) {
	b, err := encodeFrame(opHandshake, map[string]interface{}{"v": 1, "client_id": "123456789012345678"})
	if err != nil {
		t.Fatal(err)
	}
	op, n, err := decodeHeader(b[:8])
	if err != nil || op != 0 || int(n) != len(b)-8 {
		t.Fatalf("header wrong: op=%d n=%d len=%d err=%v", op, n, len(b), err)
	}
	if b[0] != 0 || b[4] != byte(len(b)-8) {
		t.Fatalf("not little endian: % x", b[:8])
	}
	var m map[string]interface{}
	if err := json.Unmarshal(b[8:], &m); err != nil || m["client_id"] != "123456789012345678" {
		t.Fatalf("body wrong: %s", b[8:])
	}
}

func TestActivityArtistThenTitle(t *testing.T) {
	act := buildActivity(Track{Artist: "Hux Flux", Title: "Circuit Breaker"}, 1700000000000, memberListAppName, "")
	p := setActivityPayload(42, act, "1")
	b, _ := json.Marshal(p)
	s := string(b)
	for _, want := range []string{`"cmd":"SET_ACTIVITY"`, `"pid":42`, `"type":2`,
		`"details":"Hux Flux"`, `"state":"Circuit Breaker"`, `"start":1700000000000`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in %s", want, s)
		}
	}
}

func TestClearHasNoActivity(t *testing.T) {
	b, _ := json.Marshal(setActivityPayload(42, nil, "2"))
	if strings.Contains(string(b), "activity") {
		t.Fatalf("clear payload should not contain activity: %s", b)
	}
}

func TestTitleOnly(t *testing.T) {
	act := buildActivity(Track{Title: "Some File"}, 0, memberListAppName, "")
	if act["details"] != "Some File" || act["state"] != nil || act["timestamps"] != nil {
		t.Fatalf("unexpected: %v", act)
	}
}

func TestClipField(t *testing.T) {
	if got := clipField("X"); utf8.RuneCountInString(got) != 2 {
		t.Errorf("1-char not padded: %q", got)
	}
	long := strings.Repeat("ä", 300)
	if got := clipField(long); utf8.RuneCountInString(got) > 128 || !strings.HasSuffix(got, "…") {
		t.Errorf("not clipped: %d runes", utf8.RuneCountInString(got))
	}
	if got := clipField("  Ωmega  "); got != "Ωmega" {
		t.Errorf("trim: %q", got)
	}
	if clipField("") != "" {
		t.Error("empty should stay empty")
	}
}

func TestSplitArtistTitle(t *testing.T) {
	cases := map[string]Track{
		"Hux Flux - Circuit Breaker": {"Hux Flux", "Circuit Breaker"},
		"Artist - Title - Part 2":    {"Artist", "Title - Part 2"},
		"JustAFileName":              {"", "JustAFileName"},
		"Psy-Fi - Track (Remix)":     {"Psy-Fi", "Track (Remix)"},
	}
	for in, want := range cases {
		if got := splitArtistTitle(in); got != want {
			t.Errorf("%q: got %+v want %+v", in, got, want)
		}
	}
}

func TestParseWindowTitle(t *testing.T) {
	cases := map[string]Track{
		"12. Hux Flux - Circuit Breaker - Winamp": {"Hux Flux", "Circuit Breaker"},
		"3. Artist - Song - Winamp [Paused]":      {"Artist", "Song"},
		"Artist - Song - Winamp [Stopped]":        {"Artist", "Song"},
		"1. Kalilaskov AS - 2 Ships - Winamp":     {"Kalilaskov AS", "2 Ships"},
	}
	for in, want := range cases {
		if got := parseWindowTitle(in); got != want {
			t.Errorf("%q: got %+v want %+v", in, got, want)
		}
	}
}

func TestSettings(t *testing.T) {
	s := parseSettings(string(rune(0xFEFF)) + "; comment\r\nclient_id = 123456789012345678\r\n")
	if s["client_id"] != "123456789012345678" || !validClientID(s["client_id"]) {
		t.Fatalf("got %v", s)
	}
	if validClientID("") || validClientID("abc") || validClientID("12345") {
		t.Error("invalid ids accepted")
	}
	if parseSettings("client_id = \r\n")["client_id"] != "" {
		t.Error("empty value")
	}
}

func TestResponseError(t *testing.T) {
	if responseError([]byte(`{"cmd":"SET_ACTIVITY","evt":"ERROR","data":{"code":4000,"message":"child \"activity\" fails"}}`)) == "" {
		t.Error("error not detected")
	}
	if responseError([]byte(`{"cmd":"SET_ACTIVITY","data":{},"evt":null}`)) != "" {
		t.Error("false error")
	}
	if !isReady([]byte(`{"cmd":"DISPATCH","evt":"READY","data":{}}`)) {
		t.Error("ready not detected")
	}
}

func TestMemberListModes(t *testing.T) {
	tr := Track{Artist: "Hux Flux", Title: "Circuit Breaker"}
	app := buildActivity(tr, 1, memberListAppName, "")
	if app["status_display_type"] != nil || app["details"] != "Hux Flux" || app["state"] != "Circuit Breaker" {
		t.Errorf("app_name: %v", app)
	}
	ar := buildActivity(tr, 1, memberListArtist, "")
	if ar["status_display_type"] != 2 || ar["details"] != "Hux Flux" || ar["state"] != "Circuit Breaker" {
		t.Errorf("artist: %v", ar)
	}
	at := buildActivity(tr, 1, memberListArtistAndTitle, "")
	if at["status_display_type"] != 2 || at["details"] != "Hux Flux - Circuit Breaker" || at["state"] != nil {
		t.Errorf("artist_and_title: %v", at)
	}
	// No artist tag: still shows the title in the member list.
	nt := buildActivity(Track{Title: "Some File"}, 1, memberListArtistAndTitle, "")
	if nt["details"] != "Some File" || nt["status_display_type"] != 2 {
		t.Errorf("no artist: %v", nt)
	}
	b, _ := json.Marshal(setActivityPayload(1, at, "1"))
	if !strings.Contains(string(b), `"status_display_type":2`) {
		t.Errorf("json: %s", b)
	}
}

func TestParseMemberList(t *testing.T) {
	for in, want := range map[string]string{"": "app_name", "app_name": "app_name", " Artist ": "artist", "ARTIST_AND_TITLE": "artist_and_title"} {
		if got, ok := parseMemberList(in); got != want || !ok {
			t.Errorf("%q -> %q %v", in, got, ok)
		}
	}
	if got, ok := parseMemberList("banana"); ok || got != "app_name" {
		t.Errorf("invalid accepted: %q", got)
	}
}

func TestParseFoobarTitle(t *testing.T) {
	type res struct {
		state int
		tr    Track
	}
	cases := map[string]res{
		"Hux Flux - Circuit Breaker":                       {statePlaying, Track{"Hux Flux", "Circuit Breaker"}},
		"Hux Flux - Circuit Breaker [foobar2000]":          {statePlaying, Track{"Hux Flux", "Circuit Breaker"}},
		"Hux Flux - Circuit Breaker  [foobar2000 v2.25.6]": {statePlaying, Track{"Hux Flux", "Circuit Breaker"}},
		"[paused] Hux Flux - Circuit Breaker":              {statePaused, Track{"Hux Flux", "Circuit Breaker"}},
		"foobar2000 v2.25.6":                               {0, Track{}},
		"foobar2000":                                       {0, Track{}},
		"":                                                 {0, Track{}},
		"? - Some Title":                                   {statePlaying, Track{"", "Some Title"}},
		"Some Artist - ?":                                  {statePlaying, Track{"", "Some Artist"}},
		"? - ?":                                            {0, Track{}},
	}
	for in, want := range cases {
		fi := parseFoobarTitle(in)
		st, tr := fi.state, fi.track
		if st != want.state || tr != want.tr {
			t.Errorf("%q: got %d %+v want %d %+v", in, st, tr, want.state, want.tr)
		}
	}
}

func TestElapsedClock(t *testing.T) {
	var c elapsedClock
	t0 := time.Unix(1000, 0)
	a := Track{"A", "Song 1"}
	b := Track{"B", "Song 2"}
	if p := c.Update(t0, statePlaying, a); p != 0 {
		t.Fatalf("start %d", p)
	}
	if p := c.Update(t0.Add(10*time.Second), statePlaying, a); p != 10000 {
		t.Fatalf("10s: %d", p)
	}
	// pause for 30 s: no counting
	c.Update(t0.Add(12*time.Second), statePaused, a)
	if p := c.Update(t0.Add(42*time.Second), statePaused, a); p != 12000 {
		t.Fatalf("paused: %d", p)
	}
	if p := c.Update(t0.Add(45*time.Second), statePlaying, a); p != 12000 {
		t.Fatalf("resume: %d", p)
	}
	if p := c.Update(t0.Add(47*time.Second), statePlaying, a); p != 14000 {
		t.Fatalf("after resume: %d", p)
	}
	// new song resets
	if p := c.Update(t0.Add(49*time.Second), statePlaying, b); p != 0 {
		t.Fatalf("new song: %d", p)
	}
	// stop resets; same song again starts from 0
	c.Update(t0.Add(50*time.Second), 0, Track{})
	if p := c.Update(t0.Add(60*time.Second), statePlaying, b); p != 0 {
		t.Fatalf("after stop: %d", p)
	}
}

func TestParsePlayer(t *testing.T) {
	for in, want := range map[string]string{"": "winamp", "Winamp": "winamp", "foobar2000": "foobar2000", " FOOBAR2000 ": "foobar2000"} {
		if got, ok := parsePlayer(in); got != want || !ok {
			t.Errorf("%q -> %q %v", in, got, ok)
		}
	}
	if _, ok := parsePlayer("vlc"); ok {
		t.Error("vlc accepted")
	}
}

func TestEmbeddedIcon(t *testing.T) {
	list, err := parseICO(noteICO)
	if err != nil || len(list) < 5 {
		t.Fatalf("icon: %v (%d images)", err, len(list))
	}
	for want, expect := range map[int]int{16: 16, 20: 20, 24: 24, 30: 32, 32: 32, 36: 40, 300: 256} {
		e, ok := pickIcon(list, want)
		if !ok || e.size != expect {
			t.Errorf("want %d: got %d", want, e.size)
		}
		if e.size == 256 { // the largest size is stored as PNG
			if string(e.data[1:4]) != "PNG" {
				t.Errorf("256: not PNG")
			}
			continue
		}
		// BMP data must start with a 40-byte BITMAPINFOHEADER of the right size
		if binary.LittleEndian.Uint32(e.data) != 40 || int(binary.LittleEndian.Uint32(e.data[4:])) != e.size ||
			int(binary.LittleEndian.Uint32(e.data[8:])) != 2*e.size {
			t.Errorf("size %d: not a BMP icon image", e.size)
		}
	}
}

func TestFoobarAlbum(t *testing.T) {
	fi := parseFoobarTitle("[paused] Globular - Self Similar // Entangled Everything [foobar2000]")
	st, tr, album := fi.state, fi.track, fi.album
	if st != statePaused || tr != (Track{"Globular", "Self Similar"}) || album != "Entangled Everything" {
		t.Fatalf("got %d %+v %q", st, tr, album)
	}
	album = parseFoobarTitle("Globular - Self Similar // ?").album
	if album != "" {
		t.Fatalf("? album: %q", album)
	}
	fi = parseFoobarTitle("Globular - Self Similar")
	tr, album = fi.track, fi.album
	if album != "" || tr.Title != "Self Similar" {
		t.Fatalf("no album: %+v %q", tr, album)
	}
}

func TestActivityCover(t *testing.T) {
	act := buildActivity(Track{"A", "B"}, 1, memberListAppName, "https://i.discogs.com/x.jpg")
	b, _ := json.Marshal(act)
	if !strings.Contains(string(b), `"assets":{"large_image":"https://i.discogs.com/x.jpg"}`) {
		t.Fatalf("no cover: %s", b)
	}
	b, _ = json.Marshal(buildActivity(Track{"A", "B"}, 1, memberListAppName, ""))
	if strings.Contains(string(b), "assets") {
		t.Fatalf("empty cover should add nothing: %s", b)
	}
}

func TestActivityName(t *testing.T) {
	b, _ := json.Marshal(withName(buildActivity(Track{"Chan", "Set"}, 1, memberListAppName, ""), "YouTube"))
	if !strings.Contains(string(b), `"name":"YouTube"`) || !strings.Contains(string(b), `"type":2`) {
		t.Fatalf("name missing: %s", b)
	}
	b, _ = json.Marshal(withName(buildActivity(Track{"A", "B"}, 1, memberListAppName, ""), ""))
	if strings.Contains(string(b), `"name"`) {
		t.Fatalf("empty name should keep the app name: %s", b)
	}
}

func TestFoobarLength(t *testing.T) {
	fi := parseFoobarTitle("Globular - Self Similar // Entangled Everything // 7:45")
	if fi.album != "Entangled Everything" || fi.durMs != 465000 || fi.track.Title != "Self Similar" {
		t.Fatalf("album+length: %+v", fi)
	}
	fi = parseFoobarTitle("Globular - Self Similar // 1:02:03")
	if fi.album != "" || fi.durMs != 3723000 {
		t.Fatalf("length only: %+v", fi)
	}
	fi = parseFoobarTitle("Globular - Self Similar // ? // 7:45")
	if fi.album != "" || fi.durMs != 465000 {
		t.Fatalf("no album: %+v", fi)
	}
	fi = parseFoobarTitle("[paused] A - B // Album // 3:00 [foobar2000]")
	if fi.state != statePaused || fi.album != "Album" || fi.durMs != 180000 {
		t.Fatalf("paused: %+v", fi)
	}
}

func TestFoobarBitrateCodec(t *testing.T) {
	cases := []struct {
		in    string
		album string
		dur   int64
		rate  int
		codec string
	}{
		{"WING - Dopamine // Dopamine // 2:08 // 1411 // FLAC", "Dopamine", 128000, 1411, "FLAC"},
		{"WING - Dopamine // Dopamine // 2:08 // 1411kbps // FLAC", "Dopamine", 128000, 1411, "FLAC"},
		{"WING - Dopamine // Dopamine // 2:08 // 320 kbps", "Dopamine", 128000, 320, ""},
		{"WING - Dopamine // Dopamine // 2:08 //  // MP3", "Dopamine", 128000, 0, "MP3"},
		{"WING - Dopamine // Dopamine // 2:08 // ", "Dopamine", 128000, 0, ""},
		{"WING - Dopamine // Dopamine // 2:08", "Dopamine", 128000, 0, ""},
		{"WING - Dopamine // 2:08 // 900 // FLAC", "", 128000, 900, "FLAC"},
		{"[paused] WING - Dopamine // ? // 2:08 // 900 // ? [foobar2000]", "", 128000, 900, ""},
		// an album that only looks like a number stays the album
		{"WING - Dopamine // 1999", "1999", 0, 0, ""},
	}
	for _, c := range cases {
		fi := parseFoobarTitle(c.in)
		if fi.track.Artist != "WING" || fi.track.Title != "Dopamine" || fi.album != c.album || fi.durMs != c.dur || fi.bitrate != c.rate || fi.codec != c.codec {
			t.Errorf("%q: got %+v", c.in, fi)
		}
	}
}
