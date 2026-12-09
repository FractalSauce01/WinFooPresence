package app

import (
	"strings"
	"testing"
)

func TestParseSettingsComments(t *testing.T) {
	text := windowsLines(string(rune(0xFEFF)) + `# header
; old style
[Discord]
client_id      = 123456789012345678   # my app
member_list    = artist
discogs_token  =                # empty, with a comment
browser_key    = abc#def-ghi-jkl
np_file        = M:\np.txt	# tab before the comment
weird          = value # one # two
nothing        =
`)
	s := parseSettings(text)
	want := map[string]string{
		"client_id": "123456789012345678", "member_list": "artist", "discogs_token": "",
		"browser_key": "abc#def-ghi-jkl", "np_file": `M:\np.txt`, "weird": "value", "nothing": "",
	}
	for k, v := range want {
		if got, ok := s[k]; !ok || got != v {
			t.Errorf("%s: got %q (present %v), want %q", k, got, ok, v)
		}
	}
	if _, ok := s["[discord]"]; ok || len(s) != len(want) {
		t.Errorf("unexpected keys: %v", s)
	}
}

func TestTemplateParses(t *testing.T) {
	for _, e := range []Edition{WinFooPresence, WinampPresence, FoobarPresence} {
		tmpl, help := settingsTemplate(e), settingsHelp(e)
		s := parseSettings(windowsLines(tmpl))
		want := map[string]string{
			"client_id": "", "member_list": "artist_and_title", "album_covers": "off",
			"discogs_token": "", "browser": "off", "browser_key": "", "browser_port": "47863",
			"np": "off", "np_file": "", "np_format": "", "np_server_file": "",
			"np_copy_hotkey": defaultCopyHotkey, "np_copy_format": "",
		}
		if e.both() {
			want["player"] = "winamp" // only WinFooPresence has a player setting
		}
		if mircEnabled {
			want["np_prefer"] = "this_pc" // only for the mIRC script
		}
		for k, v := range want {
			if got, ok := s[k]; !ok || got != v {
				t.Errorf("%s template %s: got %q (present %v), want %q", e.Name, k, got, ok, v)
			}
		}
		if len(s) != len(want) {
			t.Errorf("%s template has %d settings, want %d: %v", e.Name, len(s), len(want), s)
		}
		// every setting in the template is explained in the help file
		for k := range want {
			if !strings.Contains(help, "\n"+k+"\n") {
				t.Errorf("%s settings-help.txt doesn't explain %s", e.Name, k)
			}
		}
		if strings.Contains(windowsLines(tmpl), "\r\r") || !strings.Contains(windowsLines(tmpl), "\r\n") {
			t.Errorf("%s line endings", e.Name)
		}
	}
}

// Each program's texts only talk about its own player and its own files.
func TestEditionTexts(t *testing.T) {
	for _, e := range []Edition{WinFooPresence, WinampPresence, FoobarPresence} {
		text := settingsTemplate(e) + settingsHelp(e)
		for _, bad := range []string{"{{", "}}", "@both|", "@winamp|", "@foobar|", "@wonly|", "@fonly|", "@mirc|", "@nomirc|"} {
			if strings.Contains(text, bad) {
				t.Errorf("%s: marker %q left in the text", e.Name, bad)
			}
		}
		if !strings.HasPrefix(settingsTemplate(e), "# "+e.Name+" settings.") ||
			!strings.HasPrefix(settingsHelp(e), e.Name+" - settings explained\n") ||
			!strings.Contains(settingsHelp(e), "next to "+e.Name+".exe") ||
			!strings.Contains(settingsHelp(e), e.Name+"-covers.txt") {
			t.Errorf("%s: its own name is missing from the texts", e.Name)
		}
		if strings.Contains(text, "Winamp") != e.Winamp {
			t.Errorf("%s: mentions Winamp = %v", e.Name, !e.Winamp)
		}
		if strings.Contains(strings.ToLower(text), "foobar") != e.Foobar {
			t.Errorf("%s: mentions foobar2000 = %v", e.Name, !e.Foobar)
		}
		if strings.Contains(text, "mIRC") != mircEnabled || strings.Contains(text, ".mrc") != mircEnabled {
			t.Errorf("%s: mentions mIRC = %v with mircEnabled = %v", e.Name, !mircEnabled, mircEnabled)
		}
		if mircEnabled && !strings.Contains(text, e.Name+"-np.mrc") {
			t.Errorf("%s: the help doesn't name %s-np.mrc", e.Name, e.Name)
		}
		for _, other := range []Edition{WinFooPresence, WinampPresence, FoobarPresence} {
			// the extension keeps the WinFooPresence name, so only check the other two
			if other.Name != e.Name && other != WinFooPresence && strings.Contains(text, other.Name) {
				t.Errorf("%s: mentions %s", e.Name, other.Name)
			}
		}
	}
	if settingsHelp(WinFooPresence) == settingsHelp(WinampPresence) || settingsHelp(WinampPresence) == settingsHelp(FoobarPresence) {
		t.Error("the editions share one help text")
	}
}

func TestEditions(t *testing.T) {
	cases := []struct {
		e     Edition
		fixed string
	}{{WinFooPresence, ""}, {WinampPresence, playerWinamp}, {FoobarPresence, playerFoobar}}
	for _, c := range cases {
		if got := c.e.fixedPlayer(); got != c.fixed {
			t.Errorf("%s fixedPlayer = %q, want %q", c.e.Name, got, c.fixed)
		}
	}
	if renderText("a\n@mirc|b\n@nomirc|c\n{{players/}}", WinFooPresence, true) != "a\nb\nWinamp/foobar2000" ||
		renderText("a\n@mirc|b\n@nomirc|c\n{{players/}}", FoobarPresence, false) != "a\nc\nfoobar2000" {
		t.Error("renderText")
	}
}

func TestNPFormatSetting(t *testing.T) {
	f := "Now playing through {source}: <{artist} - >{title} [{album}] ({bitrate} kbps/{type}) - {elapsed}</{length}>< - {link}>"
	s := parseSettings("[mIRC /np]\r\nnp_format = " + f + "   # my line\r\n")
	if s["np_format"] != f {
		t.Fatalf("got %q", s["np_format"])
	}
	// the example in the help is the one tested above
	if !strings.Contains(settingsHelp(WinFooPresence), "np_format = "+f) {
		t.Fatal("help example differs")
	}
}
