package app

import (
	"strings"
	"testing"
)

func TestSetLineValue(t *testing.T) {
	cases := []struct{ line, value, want string }{
		{"client_id      =                   # your Discord Application ID", "123456789012345678",
			"client_id      = 123456789012345678 # your Discord Application ID"},
		{"member_list    = artist_and_title  # app_name, artist or artist_and_title", "artist",
			"member_list    = artist            # app_name, artist or artist_and_title"},
		{"np_file        =                   # where", "", "np_file        =                   # where"},
		{"np_file        = M:\\np.txt         # where", "", "np_file        =                   # where"},
		{"browser_key = abc#def-ghi-jkl", "new#key-12345", "browser_key = new#key-12345"},
		{"np = on\t# tab comment", "off", "np = off # tab comment"},
		{"np=on", "off", "np= off"},
		{"discogs_token  =                   # needed", "a-very-long-token-that-goes-past-the-comment-column",
			"discogs_token  = a-very-long-token-that-goes-past-the-comment-column # needed"},
		{"np_format      = Ünïcödé           # x", "ab", "np_format      = ab                # x"},
	}
	for _, c := range cases {
		got := setLineValue(c.line, c.value)
		if got != c.want {
			t.Errorf("setLineValue(%q, %q)\n got %q\nwant %q", c.line, c.value, got, c.want)
		}
		if k, _ := iniKey(c.line); parseSettings(got)[k] != c.value {
			t.Errorf("%q reads back as %q, want %q", got, parseSettings(got)[k], c.value)
		}
	}
}

func TestUpdateINI(t *testing.T) {
	text := windowsLines(`# My settings, edited by hand
[Discord]
client_id      =                   # your Discord Application ID
member_list    = artist  ; not a comment marker after a value

[Browser]
browser        = off  # my note
BROWSER_PORT   = 47863

; leftover from an old version
np = on
`)
	changes := map[string]string{
		"client_id":      "123456789012345678",
		"browser":        "on",
		"browser_port":   "50000",
		"browser_key":    "a-long-password",
		"np_copy_hotkey": "ctrl+shift+c",
		"album_covers":   "all",
	}
	got := updateINI(text, changes, WinampPresence)
	if !strings.HasPrefix(got, "# My settings, edited by hand\r\n") || strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
		t.Errorf("line endings or the header comment changed:\n%s", got)
	}
	s := parseSettings(got)
	for k, v := range changes {
		if s[k] != v {
			t.Errorf("%s = %q, want %q\n%s", k, s[k], v, got)
		}
	}
	if s["member_list"] != "artist  ; not a comment marker after a value" || s["np"] != "on" {
		t.Errorf("untouched lines changed:\n%s", got)
	}
	want := []string{
		"browser        = on   # my note",
		"BROWSER_PORT   = 50000",
		// added under its own section, after the last key there, with the template's comment
		"BROWSER_PORT   = 50000\r\nbrowser_key    = a-long-password   # your own password",
		// a section the file doesn't have goes at the end
		"np = on\r\n\r\n[Album covers]\r\nalbum_covers   = all               # off, all",
	}
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in:\n%s", w, got)
		}
	}
	if !strings.HasSuffix(got, "\r\n") {
		t.Errorf("no line break at the end:\n%q", got)
	}
	// the new np_copy_hotkey goes into the /np section, which here doesn't exist
	if i, j := strings.Index(got, "[Album covers]"), strings.Index(got, "np_copy_hotkey"); i < 0 || j < i {
		t.Errorf("np_copy_hotkey placement:\n%s", got)
	}
	// nothing changed = the same text
	if updateINI(text, nil, WinampPresence) != text {
		t.Error("an empty change altered the file")
	}
}

// The template, changed through the window and read back, keeps every value.
func TestUpdateINITemplate(t *testing.T) {
	for _, e := range []Edition{WinFooPresence, WinampPresence, FoobarPresence} {
		keys, _ := templateKeys(e)
		changes := map[string]string{}
		for i, k := range keys {
			changes[k] = "v" + strings.Repeat("x", i)
		}
		tmpl := windowsLines(settingsTemplate(e))
		got := updateINI(tmpl, changes, e)
		s := parseSettings(got)
		for k, v := range changes {
			if s[k] != v {
				t.Errorf("%s: %s = %q, want %q", e.Name, k, s[k], v)
			}
		}
		if strings.Count(got, "\n") != strings.Count(tmpl, "\n") {
			t.Errorf("%s: lines were added or lost", e.Name)
		}
	}
}

func TestValidateForm(t *testing.T) {
	good := map[string]string{
		"client_id": "123456789012345678", "member_list": "artist_and_title", "player": "foobar2000",
		"album_covers": "discogs, deezer", "discogs_token": "tok", "browser": "on",
		"browser_key": "123456789012", "browser_port": "47863", "np": "on", "np_file": `M:\np.txt`,
		"np_server_file": `M:\np-server.txt`, "np_prefer": "server", "np_format": "{artist} - {title}",
		"np_copy_hotkey": "ctrl+alt+n", "np_copy_format": "",
	}
	if p := validateForm(good, WinFooPresence); len(p) != 0 {
		t.Errorf("good values: %v", p)
	}
	bad := map[string]string{
		"client_id": "12", "album_covers": "discogs", "discogs_token": "", "browser": "on",
		"browser_key": "short", "browser_port": "80", "np_copy_hotkey": "n",
		"np_copy_format": "{song}", "np_file": "a # b",
	}
	p := validateForm(bad, WinFooPresence)
	var keys []string
	for _, x := range p {
		keys = append(keys, x.Key)
	}
	want := "client_id discogs_token browser_key browser_port np_file np_copy_hotkey np_copy_format"
	if strings.Join(keys, " ") != want {
		t.Errorf("problems for %v, want %s: %v", keys, want, p)
	}
	// the browser key only matters when the browser is on
	if p := validateForm(map[string]string{"browser": "off", "browser_key": ""}, WinampPresence); len(p) != 0 {
		t.Errorf("browser off: %v", p)
	}
}

func TestCoverSourcesValue(t *testing.T) {
	cases := []struct {
		ticked  []string
		current string
		want    string
	}{
		{nil, "", "off"},
		{nil, "discogs", "off"},
		{[]string{"discogs", "musicbrainz", "deezer", "itunes"}, "off", "all"},
		{[]string{"deezer", "itunes"}, "itunes, deezer", "itunes, deezer"}, // own order kept
		{[]string{"discogs", "itunes"}, "itunes, deezer", "discogs, itunes"},
		{[]string{"discogs", "musicbrainz", "deezer", "itunes"}, "all", "all"},
	}
	for _, c := range cases {
		if got := coverSourcesValue(c.ticked, c.current); got != c.want {
			t.Errorf("coverSourcesValue(%v, %q) = %q, want %q", c.ticked, c.current, got, c.want)
		}
	}
}

func TestHotkeyString(t *testing.T) {
	cases := []struct {
		mods, vk uint32
		want     string
		ok       bool
	}{
		{modControl | modAlt, 'N', "ctrl+alt+n", true},
		{modControl | modShift, '7', "ctrl+shift+7", true},
		{0, 0x78, "f9", true},
		{modAlt, 0x22, "alt+pagedown", true},
		{modShift, 'N', "shift+n", false}, // would fire while typing
		{modControl, 0x60, "", false},     // numpad 0: not supported
	}
	for _, c := range cases {
		got, ok := hotkeyString(c.mods, c.vk)
		if got != c.want || ok != c.ok {
			t.Errorf("hotkeyString(%x, %x) = %q, %v; want %q, %v", c.mods, c.vk, got, ok, c.want, c.ok)
		}
	}
}

func TestSameSetting(t *testing.T) {
	defaults := parseSettings(settingsTemplate(WinFooPresence))
	cases := []struct {
		key, cur string
		present  bool
		v        string
		same     bool
	}{
		{"np_copy_hotkey", "", false, "ctrl+alt+n", true}, // missing = the default
		{"np_copy_hotkey", "", true, "ctrl+alt+n", false}, // empty = off, now switched on
		{"np_copy_hotkey", "Ctrl + Alt + N", true, "ctrl+alt+n", true},
		{"np", "", true, "off", true},
		{"np", "OFF", true, "off", true},
		{"np", "", true, "on", false},
		{"np_prefer", "", false, "this_pc", true},
		{"browser_port", "", true, "47863", true},
		{"member_list", "artist", true, "artist_and_title", false},
		{"browser_key", "Secret-12345", true, "secret-12345", false},
		{"np_format", "{Title}", true, "{title}", false},
	}
	for _, c := range cases {
		if c.key == "np_prefer" && !mircEnabled {
			continue // not in nomirc builds
		}
		if got := sameSetting(c.key, c.cur, c.present, c.v, defaults); got != c.same {
			t.Errorf("sameSetting(%s, %q, %v, %q) = %v", c.key, c.cur, c.present, c.v, got)
		}
	}
}
