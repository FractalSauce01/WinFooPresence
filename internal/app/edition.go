package app

// Editions: one source, three programs. Each program in cmd/ passes its edition to Run.

import "strings"

// Edition says which program this is and which music players it reads.
type Edition struct {
	Name   string // program name: the .exe, tray, log, covers cache and mIRC script names
	Winamp bool   // reads Winamp
	Foobar bool   // reads foobar2000
}

// The three programs.
var (
	WinFooPresence = Edition{Name: "WinFooPresence", Winamp: true, Foobar: true}
	WinampPresence = Edition{Name: "WinampPresence", Winamp: true}
	FoobarPresence = Edition{Name: "FoobarPresence", Foobar: true}
)

// appName is the running program's name; Run sets it from the edition.
var appName = WinFooPresence.Name

// instanceMutex is the same for all three programs, so only one of them runs at a time
// (they would fight over the Discord status and the browser port).
const instanceMutex = `Local\WinFooPresence`

// both: the user picks the player with the player setting.
func (e Edition) both() bool { return e.Winamp && e.Foobar }

// fixedPlayer is the only player a single-player edition reads ("" when both).
func (e Edition) fixedPlayer() string {
	switch {
	case e.both():
		return ""
	case e.Foobar:
		return playerFoobar
	}
	return playerWinamp
}

// playerNames: "Winamp", "foobar2000", or both joined with sep.
func (e Edition) playerNames(sep string) string {
	var n []string
	if e.Winamp {
		n = append(n, "Winamp")
	}
	if e.Foobar {
		n = append(n, "foobar2000")
	}
	return strings.Join(n, sep)
}

// renderText fills in an edition's text (the settings template and help).
//
// Lines can start with a marker; the line is kept only when it applies:
//
//	@both|    both players (WinFooPresence)
//	@winamp|  this edition reads Winamp
//	@foobar|  this edition reads foobar2000
//	@wonly|   Winamp only (WinampPresence)
//	@fonly|   foobar2000 only (FoobarPresence)
//	@mirc|    built with the mIRC script (no nomirc tag)
//	@nomirc|  built without the mIRC script
//
// And these are filled in anywhere:
//
//	{{name}}     the program name
//	{{player}}   the first player: Winamp, or foobar2000 for FoobarPresence
//	{{lastplayer}} the last player: foobar2000, or Winamp for WinampPresence
//	{{players/}} Winamp/foobar2000, Winamp or foobar2000
//	{{players,}} Winamp, foobar2000 / Winamp / foobar2000
func renderText(text string, e Edition, mirc bool) string {
	keep := map[string]bool{
		"both":   e.both(),
		"winamp": e.Winamp,
		"foobar": e.Foobar,
		"wonly":  e.Winamp && !e.Foobar,
		"fonly":  e.Foobar && !e.Winamp,
		"mirc":   mirc,
		"nomirc": !mirc,
	}
	lines := strings.Split(text, "\n")
	out := lines[:0]
	for _, l := range lines {
		if strings.HasPrefix(l, "@") {
			if i := strings.Index(l, "|"); i > 0 {
				if !keep[l[1:i]] {
					continue
				}
				l = l[i+1:]
			}
		}
		out = append(out, l)
	}
	first, last := "Winamp", "foobar2000"
	if !e.Winamp {
		first = "foobar2000"
	}
	if !e.Foobar {
		last = "Winamp"
	}
	return strings.NewReplacer(
		"{{name}}", e.Name,
		"{{player}}", first,
		"{{lastplayer}}", last,
		"{{players/}}", e.playerNames("/"),
		"{{players,}}", e.playerNames(", "),
	).Replace(strings.Join(out, "\n"))
}
