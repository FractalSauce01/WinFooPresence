package app

// mIRC /np: the program writes the current line to nowplaying.txt, and a small
// mIRC script (<program>-np.mrc) posts it when you type /np.

import (
	"fmt"
	"log"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type npInfo struct {
	Source string // Winamp, foobar2000, YouTube, SoundCloud, Mixcloud
	Artist string
	Title  string
	Album  string
	PosMs  int64
	DurMs  int64 // 0 = unknown (e.g. a livestream)
	Link   string

	Bitrate int    // kbps, 0 = unknown
	Type    string // FLAC, MP3, ... ("" = unknown)
}

// formatClock: 3:21, or 1:02:03 for an hour or longer.
func formatClock(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	s := ms / 1000
	h, m, sec := s/3600, (s%3600)/60, s%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, sec)
	}
	return fmt.Sprintf("%d:%02d", m, sec)
}

// ircSafe removes line breaks and control characters, which would break the line in IRC.
func ircSafe(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// npLine builds: Now playing through foobar2000: Artist - Title [Album] - 3:21/7:45 - link
// Parts that are unknown are left out.
func npLine(n npInfo) string {
	title := ircSafe(n.Title)
	if title == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("Now playing through " + ircSafe(n.Source) + ": ")
	if a := ircSafe(n.Artist); a != "" {
		b.WriteString(a + " - ")
	}
	b.WriteString(title)
	if al := ircSafe(n.Album); al != "" {
		b.WriteString(" [" + al + "]")
	}
	b.WriteString(" - " + formatClock(n.PosMs))
	if n.DurMs > 0 {
		b.WriteString("/" + formatClock(n.DurMs))
	}
	if l := ircSafe(n.Link); l != "" {
		b.WriteString(" - " + l)
	}
	return b.String()
}

// npPlaceholders are the names np_format understands, as {name}.
var npPlaceholders = []string{"source", "artist", "title", "album", "bitrate", "type", "elapsed", "length", "link"}

func (n npInfo) value(name string) string {
	switch name {
	case "source":
		return ircSafe(n.Source)
	case "artist":
		return ircSafe(n.Artist)
	case "title":
		return ircSafe(n.Title)
	case "album":
		return ircSafe(n.Album)
	case "bitrate":
		if n.Bitrate > 0 {
			return strconv.Itoa(n.Bitrate)
		}
		return ""
	case "type":
		return ircSafe(n.Type)
	case "elapsed":
		return formatClock(n.PosMs)
	case "length":
		if n.DurMs > 0 {
			return formatClock(n.DurMs)
		}
		return ""
	case "link":
		return ircSafe(n.Link)
	}
	return ""
}

// npFormatLine fills in np_format. A part in ( ) or [ ] is left out when a {name}
// inside it has no value; < > work the same but are not shown themselves.
// An empty format gives the standard line.
func npFormatLine(n npInfo, format string) string {
	if strings.TrimSpace(format) == "" {
		return npLine(n)
	}
	if ircSafe(n.Title) == "" {
		return ""
	}
	r := []rune(format)
	pair := matchBrackets(r)
	out, _ := renderNP(r, 0, len(r), pair, n)
	return strings.Join(strings.Fields(out), " ")
}

var npOpeners = map[rune]rune{'(': ')', '[': ']', '<': '>'}

// matchBrackets finds the closing bracket for each opening one (-1 = none: shown as text).
func matchBrackets(r []rune) []int {
	pair := make([]int, len(r))
	var stack []int
	for i := range r {
		pair[i] = -1
		if _, ok := npOpeners[r[i]]; ok {
			stack = append(stack, i)
			continue
		}
		for j := len(stack) - 1; j >= 0; j-- {
			if npOpeners[r[stack[j]]] == r[i] {
				pair[stack[j]], pair[i] = i, stack[j]
				stack = stack[:j]
				break
			}
		}
	}
	return pair
}

// renderNP fills in r[from:to]; missing is true when a {name} in it had no value.
func renderNP(r []rune, from, to int, pair []int, n npInfo) (string, bool) {
	var b strings.Builder
	missing := false
	for i := from; i < to; i++ {
		c := r[i]
		if c == '{' {
			if end := indexRune(r, '}', i+1, to); end > 0 {
				name := strings.ToLower(strings.TrimSpace(string(r[i+1 : end])))
				if isNPPlaceholder(name) {
					v := n.value(name)
					if v == "" {
						missing = true
					}
					b.WriteString(v)
					i = end
					continue
				}
			}
		}
		if closer, ok := npOpeners[c]; ok && pair[i] > i && pair[i] < to {
			inner, innerMissing := renderNP(r, i+1, pair[i], pair, n)
			if !innerMissing {
				if c == '<' {
					b.WriteString(inner)
				} else {
					b.WriteRune(c)
					b.WriteString(inner)
					b.WriteRune(closer)
				}
			}
			i = pair[i]
			continue
		}
		b.WriteRune(c)
	}
	return b.String(), missing
}

func indexRune(r []rune, c rune, from, to int) int {
	for i := from; i < to; i++ {
		if r[i] == c {
			return i
		}
	}
	return -1
}

func isNPPlaceholder(name string) bool {
	for _, p := range npPlaceholders {
		if p == name {
			return true
		}
	}
	return false
}

// unknownPlaceholders lists {names} in the format that aren't known (shown as typed).
func unknownPlaceholders(format string) []string {
	var out []string
	for _, m := range reNPName.FindAllStringSubmatch(format, -1) {
		if name := strings.ToLower(strings.TrimSpace(m[1])); !isNPPlaceholder(name) {
			out = append(out, m[0])
		}
	}
	return out
}

var reNPName = regexp.MustCompile(`\{([^{}]*)\}`)

// fileType: "FLAC" for D:\Music\song.flac; "" for streams and odd names.
func fileType(path string) string {
	if strings.Contains(path, "://") {
		return ""
	}
	i := strings.LastIndexAny(path, ".\\/")
	if i < 0 || path[i] != '.' {
		return ""
	}
	ext := path[i+1:]
	if ext == "" || len(ext) > 5 {
		return ""
	}
	for _, c := range ext {
		if !unicode.IsLetter(c) && !unicode.IsDigit(c) {
			return ""
		}
	}
	return strings.ToUpper(ext)
}

// parseLength reads "7:45" or "1:58:20" (foobar2000's %length%).
func parseLength(s string) (int64, bool) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	var total int64
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || (i > 0 && (len(p) != 2 || n > 59)) {
			return 0, false
		}
		total = total*60 + int64(n)
	}
	return total * 1000, true
}

// cleanLink keeps only https links to the three sites, without tracking extras.
func cleanLink(raw, site string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" {
		return ""
	}
	host := strings.ToLower(u.Host)
	switch site {
	case "youtube":
		if host != "www.youtube.com" && host != "youtube.com" && host != "youtu.be" {
			return ""
		}
		v := u.Query().Get("v")
		if host == "youtu.be" {
			v = strings.Trim(u.Path, "/")
		}
		if v == "" || len(v) > 20 {
			return ""
		}
		return "https://www.youtube.com/watch?v=" + url.QueryEscape(v)
	case "soundcloud":
		if host != "soundcloud.com" && host != "www.soundcloud.com" {
			return ""
		}
	case "mixcloud":
		if host != "www.mixcloud.com" && host != "mixcloud.com" {
			return ""
		}
	default:
		return ""
	}
	if u.Path == "" || u.Path == "/" {
		return ""
	}
	return "https://" + host + u.EscapedPath()
}

// npWriter keeps nowplaying.txt up to date: line 1 = the /np text (empty when nothing
// plays), line 2 = time of writing, so the mIRC script can tell if the app stopped.
// Line 3 = "Artist - Title" and line 4 = the source (e.g. foobar2000), so the other PC's
// tray menu can show the song whatever np_format is. Older readers only use lines 1 and 2.
type npWriter struct {
	path      string
	lastLine  string
	lastTrack string
	lastWrite time.Time
}

const npRefresh = 5 * time.Second

// npTrackLines is lines 3 and 4 of the /np file for what plays (empty when nothing plays).
func npTrackLines(n npInfo) string {
	title := ircSafe(n.Title)
	if title == "" {
		return ""
	}
	if a := ircSafe(n.Artist); a != "" {
		title = a + " - " + title
	}
	return title + "\r\n" + ircSafe(n.Source) + "\r\n"
}

// Update writes line (the /np text) and track (npTrackLines) when they change, and
// every npRefresh so readers can see the program still runs.
func (w *npWriter) Update(line, track string, now time.Time) error {
	if line == w.lastLine && track == w.lastTrack && now.Sub(w.lastWrite) < npRefresh && !w.lastWrite.IsZero() {
		return nil
	}
	if line == "" {
		track = ""
	}
	content := line + "\r\n" + strconv.FormatInt(now.Unix(), 10) + "\r\n" + track
	tmp := w.path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0644); err != nil {
		return err
	}
	if err := os.Rename(tmp, w.path); err != nil {
		// mIRC may be reading the file at this exact moment: write it directly instead
		os.Remove(tmp)
		if err := os.WriteFile(w.path, []byte(content), 0644); err != nil {
			return err
		}
	}
	w.lastLine, w.lastTrack, w.lastWrite = line, track, now
	return nil
}

// mircScript is the /np command for mIRC. It reads this PC's nowplaying.txt and, if set,
// the server's file on a shared folder. $read with the n switch never evaluates the text,
// so song titles with $ or % in them can't run anything in mIRC.
// name: the program name. preferServer: when both play, show the server's music instead of this PC's.
func mircScript(name, npPath, scriptPath, serverPath string, preferServer bool) string {
	first, second := "%here", "%server"
	if preferServer {
		first, second = "%server", "%here"
	}
	lines := []string{
		"; " + name + " /np for mIRC. Made by " + name + ".exe (it rewrites this file on start).",
		"; Load it once in mIRC with:   /load -rs1 \"" + scriptPath + "\"",
		"; (-rs1 loads it first, so this /np wins over other scripts with an /np command)",
		"; Then type /np in a channel or query.",
		"alias np {",
		"  var %here = $wfp.np(" + npPath + ")",
	}
	if serverPath != "" {
		lines = append(lines, "  var %server = $wfp.np("+serverPath+")")
	} else {
		lines = append(lines, "  var %server = $null")
	}
	lines = append(lines,
		"  if ((%here == $null) && (%server == $null)) {",
		"    if ("+aliveCondition(npPath, serverPath)+") { echo $color(info) -a * /np: nothing is playing right now }",
		"    else { echo $color(info) -a * /np: "+name+" isn't running, or np = off in its settings.ini }",
		"    return",
		"  }",
		"  var %line = "+first,
		"  if (%line == $null) { var %line = "+second+" }",
		"  if (($active ischan) || ($query($active))) { say %line }",
		"  else { echo $color(info) -a * /np only works in a channel or query. It would say: %line }",
		"}",
		"; $wfp.np(file): the line in a /np file, or nothing if it's empty or out of date",
		"alias -l wfp.np {",
		"  if (!$wfp.alive($1)) { return }",
		"  return $read($1, n, 1)",
		"}",
		"; $wfp.alive(file): is the file there and written in the last minute (allows some clock difference)",
		"alias -l wfp.alive {",
		"  if (!$isfile($1)) { return $false }",
		"  var %time = $read($1, n, 2)",
		"  if (%time !isnum) { return $false }",
		"  return $iif($abs($calc($ctime - %time)) <= 60, $true, $false)",
		"}",
	)
	return strings.Join(lines, "\r\n") + "\r\n"
}

// aliveCondition: true in mIRC when this PC's file (or the server's) is up to date.
func aliveCondition(npPath, serverPath string) string {
	if serverPath == "" {
		return "$wfp.alive(" + npPath + ")"
	}
	return "($wfp.alive(" + npPath + ")) || ($wfp.alive(" + serverPath + "))"
}

// npFileLine reads a /np file's content (see npWriter): the line, if the file was
// written in the last minute (allowing some clock difference between PCs), like the
// mIRC script's check.
func npFileLine(content string, now time.Time) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	if len(lines) < 2 {
		return "", false
	}
	t, err := strconv.ParseInt(strings.TrimSpace(lines[1]), 10, 64)
	if err != nil {
		return "", false
	}
	if d := now.Unix() - t; d > 60 || d < -60 {
		return "", false
	}
	line := ircSafe(lines[0])
	return line, line != ""
}

// readNPFile reads the other PC's /np file (np_server_file).
func readNPFile(path string, now time.Time) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return npFileLine(string(data), now)
}

// npFileSong reads a /np file's content for the tray menu: "Artist - Title (source)"
// from lines 3 and 4, or line 1 as it is when the other PC runs an older version.
// Empty when nothing plays there or the file is out of date (see npFileLine).
func npFileSong(content string, now time.Time) string {
	line, ok := npFileLine(content, now)
	if !ok {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	if len(lines) < 3 || ircSafe(lines[2]) == "" {
		return line
	}
	song := ircSafe(lines[2])
	if len(lines) > 3 {
		if src := ircSafe(lines[3]); src != "" {
			song += " (" + src + ")"
		}
	}
	return song
}

// serverWatcher follows the other PC's /np file (np_server_file). It only reads the
// file again when its time or size changed, so a slow shared folder isn't read every round.
type serverWatcher struct {
	path    string
	modTime time.Time
	size    int64
	content string
	err     string // the last problem, logged once
}

// Song is what plays on the other PC now, or "" (see npFileSong).
func (w *serverWatcher) Song(now time.Time) string {
	fi, err := os.Stat(w.path)
	if err == nil && (!fi.ModTime().Equal(w.modTime) || fi.Size() != w.size) {
		var data []byte
		if data, err = os.ReadFile(w.path); err == nil {
			w.modTime, w.size, w.content = fi.ModTime(), fi.Size(), string(data)
		}
	}
	if err != nil {
		if err.Error() != w.err {
			log.Println("Could not read the other PC's /np file (will keep trying):", err)
			w.err = err.Error()
		}
		w.modTime, w.size, w.content = time.Time{}, 0, ""
		return ""
	}
	if w.err != "" {
		log.Println("Reading the other PC's /np file works again")
		w.err = ""
	}
	return npFileSong(w.content, now)
}

// menuText makes s safe as a tray menu item: a single & would underline the next letter
// (as in "Simon & Garfunkel"), so it's doubled, and long text is cut at 100 characters.
func menuText(s string) string {
	if r := []rune(s); len(r) > 100 {
		s = string(r[:99]) + "…"
	}
	return strings.ReplaceAll(s, "&", "&&")
}
