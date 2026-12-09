package app

// The settings window's logic that doesn't need Windows: writing changed values back
// into settings.ini without losing its comments and layout, and checking the values.

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// iniKeyLine is a key in the settings template: its section header and template line.
type iniKeyLine struct {
	section string // e.g. "[Discord]"
	line    string // e.g. "client_id      =                   # your Discord Application ID"
}

// templateKeys lists the settings of an edition in template order.
func templateKeys(e Edition) ([]string, map[string]iniKeyLine) {
	var keys []string
	info := map[string]iniKeyLine{}
	section := ""
	for _, l := range strings.Split(settingsTemplate(e), "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "[") {
			section = t
			continue
		}
		if k, ok := iniKey(l); ok {
			keys = append(keys, k)
			info[k] = iniKeyLine{section, l}
		}
	}
	return keys, info
}

// iniKey is the key of a "key = value" line, read the same way as parseSettings.
func iniKey(line string) (string, bool) {
	t := strings.TrimSpace(strings.TrimPrefix(line, string(rune(0xFEFF))))
	if t == "" || t[0] == '#' || t[0] == ';' || t[0] == '[' {
		return "", false
	}
	i := strings.Index(t, "=")
	if i <= 0 {
		return "", false
	}
	return strings.ToLower(strings.TrimSpace(t[:i])), true
}

// setLineValue replaces the value in a "key = value   # comment" line. The key part stays
// as it was, and the comment stays in its column when the value fits before it.
func setLineValue(line, value string) string {
	i := strings.Index(line, "=")
	if i < 0 {
		return line
	}
	prefix, rest := line[:i+1], line[i+1:]
	comment, col := "", -1
	if t := strings.TrimLeft(rest, " \t"); strings.HasPrefix(t, "#") {
		col = len(line) - len(t)
	} else {
		for k := 1; k < len(rest); k++ {
			if rest[k] == '#' && (rest[k-1] == ' ' || rest[k-1] == '\t') {
				col = len(prefix) + k
				break
			}
		}
	}
	if col >= 0 {
		comment = line[col:]
	}
	out := prefix
	if value != "" {
		out += " " + value
	}
	if comment == "" {
		return out
	}
	if n := len([]rune(out)); n < len([]rune(line[:col])) {
		out += strings.Repeat(" ", len([]rune(line[:col]))-n)
	} else {
		out += " "
	}
	return out + comment
}

// updateINI writes changed values into the text of settings.ini. Every line with that key
// gets the new value; a key that isn't there yet is added at the end of its section (or
// with its section at the end of the file), with the comment from the template.
func updateINI(text string, changes map[string]string, e Edition) string {
	nl := "\n"
	if strings.Contains(text, "\r\n") {
		nl = "\r\n"
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	found := map[string]bool{}
	for i, l := range lines {
		if k, ok := iniKey(l); ok {
			if v, ok := changes[k]; ok {
				lines[i] = setLineValue(l, v)
				found[k] = true
			}
		}
	}
	keys, info := templateKeys(e)
	var missing []string
	for _, k := range keys {
		if _, ok := changes[k]; ok && !found[k] {
			missing = append(missing, k)
		}
	}
	// keys the template doesn't know (shouldn't happen) go at the end, in a fixed order
	var extra []string
	for k := range changes {
		if _, ok := info[k]; !ok && !found[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)

	for _, k := range missing {
		newLine := setLineValue(info[k].line, changes[k])
		at := -1 // insert after this line
		for i, l := range lines {
			if strings.EqualFold(strings.TrimSpace(l), info[k].section) {
				at = i
				for j := i + 1; j < len(lines); j++ {
					t := strings.TrimSpace(lines[j])
					if strings.HasPrefix(t, "[") {
						break
					}
					// after the last setting of this section (sections are only for grouping,
					// so a stray setting from elsewhere may follow; it's skipped)
					if lk, ok := iniKey(lines[j]); ok && info[lk].section == info[k].section {
						at = j
					}
				}
			}
		}
		if at >= 0 {
			lines = append(lines[:at+1], append([]string{newLine}, lines[at+1:]...)...)
			continue
		}
		lines = appendAtEnd(lines, "", info[k].section, newLine)
	}
	for _, k := range extra {
		lines = appendAtEnd(lines, k+" = "+changes[k])
	}
	return strings.Join(lines, nl)
}

// appendAtEnd adds lines before the file's last empty line, so it keeps ending with a line break.
func appendAtEnd(lines []string, add ...string) []string {
	end := len(lines)
	if end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	out := append([]string{}, lines[:end]...)
	out = append(out, add...)
	return append(out, lines[end:]...)
}

// formProblem is a value the window won't save, with what's wrong.
type formProblem struct {
	Key string
	Msg string
}

// validateForm checks the values the window is about to save. The problems come in
// template order, so the window can jump to the first one.
func validateForm(v map[string]string, e Edition) []formProblem {
	var out []formProblem
	add := func(k, format string, a ...interface{}) { out = append(out, formProblem{k, fmt.Sprintf(format, a...)}) }
	keys, _ := templateKeys(e)
	for _, k := range keys {
		val, ok := v[k]
		if !ok {
			continue
		}
		if msg := unsafeIniValue(val); msg != "" {
			add(k, "%s %s.", k, msg)
			continue
		}
		switch k {
		case "client_id":
			if !validClientID(val) {
				add(k, "The Discord Application ID is a long number (15 to 25 digits). "+
					"Find it in the Discord Developer Portal > your application > General Information.")
			}
		case "member_list":
			if _, ok := parseMemberList(val); !ok {
				add(k, "member_list must be app_name, artist or artist_and_title.")
			}
		case "player":
			if _, ok := parsePlayer(val); !ok {
				add(k, "player must be winamp or foobar2000.")
			}
		case "album_covers":
			names, unknown := parseCoverSources(val)
			if len(unknown) > 0 {
				add(k, "album_covers contains %s, which is not a known source.", strings.Join(unknown, ", "))
			}
			for _, n := range names {
				if n == "discogs" && strings.TrimSpace(v["discogs_token"]) == "" {
					add("discogs_token", "Discogs needs your Discogs token. Paste it, or untick Discogs.")
				}
			}
		case "browser_key":
			if strings.EqualFold(v["browser"], "on") && len(val) < minBrowserKeyLen {
				add(k, "The browser key must be at least %d characters (make up a password, and "+
					"enter the same one in the extension).", minBrowserKeyLen)
			}
		case "browser_port":
			if n, err := strconv.Atoi(val); val != "" && (err != nil || n < 1024 || n > 65535) {
				add(k, "The browser port must be a number from 1024 to 65535 (default %d).", defaultBrowserPort)
			}
		case "np_prefer":
			if s := strings.ToLower(val); s != "" && s != "this_pc" && s != "server" {
				add(k, "np_prefer must be this_pc or server.")
			}
		case "np_format", "np_copy_format":
			if unknown := unknownPlaceholders(val); len(unknown) > 0 {
				add(k, "%s contains %s, which is not a known part. Known parts: {%s}.",
					k, strings.Join(unknown, ", "), strings.Join(npPlaceholders, "}, {"))
			}
		case "np_copy_hotkey":
			if _, _, err := parseHotkey(val); err != nil {
				add(k, "The copy shortcut is not valid: %v.", err)
			}
		}
	}
	return out
}

// unsafeIniValue says why a value can't be written to settings.ini as it is ("" = fine).
func unsafeIniValue(v string) string {
	switch {
	case strings.ContainsAny(v, "\r\n"):
		return "can't contain a line break"
	case strings.HasPrefix(v, "#"):
		return "can't start with #"
	case strings.Contains(v, " #") || strings.Contains(v, "\t#"):
		return "can't contain a # after a space (settings.ini would read the rest as a comment)"
	}
	return ""
}

// coverSourcesValue is album_covers for the ticked sources (in the standard order).
// When the ticked sources are the ones already set, the current text stays, so a
// hand-written order (e.g. "itunes, deezer") isn't lost.
func coverSourcesValue(ticked []string, current string) string {
	names, unknown := parseCoverSources(current)
	if len(unknown) == 0 && sameSet(names, ticked) && strings.TrimSpace(current) != "" {
		return strings.TrimSpace(current)
	}
	switch len(ticked) {
	case 0:
		return "off"
	case 4:
		return "all"
	}
	return strings.Join(ticked, ", ")
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	m := map[string]bool{}
	for _, x := range a {
		m[x] = true
	}
	for _, x := range b {
		if !m[x] {
			return false
		}
	}
	return true
}

// hotkeyString turns modifier flags and a virtual-key code into the np_copy_hotkey text,
// e.g. "ctrl+alt+n". false when the key isn't one np_copy_hotkey supports.
func hotkeyString(mods, vk uint32) (string, bool) {
	var parts []string
	for _, m := range []struct {
		flag uint32
		name string
	}{{modControl, "ctrl"}, {modAlt, "alt"}, {modShift, "shift"}, {modWin, "win"}} {
		if mods&m.flag != 0 {
			parts = append(parts, m.name)
		}
	}
	key := ""
	switch {
	case vk >= 'A' && vk <= 'Z', vk >= '0' && vk <= '9':
		key = strings.ToLower(string(rune(vk)))
	case vk >= 0x70 && vk <= 0x87:
		key = "f" + strconv.Itoa(int(vk-0x70+1))
	default:
		for name, k := range namedKeys {
			if k.vk == vk {
				key = name
			}
		}
	}
	if key == "" {
		return "", false
	}
	s := strings.Join(append(parts, key), "+")
	if _, on, err := parseHotkey(s); err != nil || !on {
		return s, false
	}
	return s, true
}

// sameSetting: would writing v change what the program does with cur?
func sameSetting(key, cur string, present bool, v string, defaults map[string]string) bool {
	if key == "np_copy_hotkey" {
		if !present {
			cur = defaultCopyHotkey
		}
		return strings.EqualFold(strings.ReplaceAll(cur, " ", ""), v)
	}
	switch key {
	case "client_id", "discogs_token", "browser_key", "np_file", "np_server_file", "np_format", "np_copy_format":
		return cur == v // exact: these are IDs, passwords, paths and formats
	}
	if strings.EqualFold(cur, v) {
		return true
	}
	return cur == "" && strings.EqualFold(defaults[key], v)
}
