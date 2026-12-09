package app

// The copy shortcut (np_copy_hotkey): a key combination like ctrl+alt+n that copies the
// now-playing line to the clipboard as plain text.

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// defaultCopyHotkey is used when settings.ini has no np_copy_hotkey line at all.
const defaultCopyHotkey = "ctrl+alt+n"

// RegisterHotKey modifier flags.
const (
	modAlt      = 0x0001
	modControl  = 0x0002
	modShift    = 0x0004
	modWin      = 0x0008
	modNoRepeat = 0x4000
)

// hotkey is a parsed shortcut: modifier flags and a Windows virtual-key code.
type hotkey struct {
	Mods uint32
	VK   uint32
	Name string // as shown to the user, e.g. Ctrl+Alt+N
}

// namedKeys are the keys besides A-Z, 0-9 and F1-F24, with their virtual-key codes.
var namedKeys = map[string]struct {
	vk   uint32
	name string
}{
	"space": {0x20, "Space"}, "pageup": {0x21, "PageUp"}, "pagedown": {0x22, "PageDown"},
	"end": {0x23, "End"}, "home": {0x24, "Home"}, "left": {0x25, "Left"}, "up": {0x26, "Up"},
	"right": {0x27, "Right"}, "down": {0x28, "Down"}, "insert": {0x2D, "Insert"},
	"delete": {0x2E, "Delete"}, "pause": {0x13, "Pause"}, "scrolllock": {0x91, "ScrollLock"},
}

// parseHotkey reads "ctrl+alt+n". Modifiers: ctrl, alt, shift, win. Keys: a-z, 0-9,
// f1-f24 and the names in namedKeys. Letters, digits and the named keys need at least
// one modifier besides shift, so normal typing never triggers it. "" or off = no shortcut.
func parseHotkey(s string) (hotkey, bool, error) {
	s = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), " ", ""))
	if s == "" || s == "off" {
		return hotkey{}, false, nil
	}
	parts := strings.Split(s, "+")
	var hk hotkey
	var names []string
	key := ""
	for i, p := range parts {
		var mod uint32
		var name string
		switch p {
		case "ctrl", "control":
			mod, name = modControl, "Ctrl"
		case "alt":
			mod, name = modAlt, "Alt"
		case "shift":
			mod, name = modShift, "Shift"
		case "win", "windows":
			mod, name = modWin, "Win"
		}
		if mod != 0 {
			if i == len(parts)-1 {
				return hotkey{}, false, fmt.Errorf("%q has no key after %s", s, name)
			}
			if hk.Mods&mod != 0 {
				return hotkey{}, false, fmt.Errorf("%q has %s twice", s, name)
			}
			hk.Mods |= mod
			names = append(names, name)
			continue
		}
		if i != len(parts)-1 {
			return hotkey{}, false, fmt.Errorf("%q: %q is not ctrl, alt, shift or win", s, p)
		}
		key = p
	}
	fkey := false
	switch {
	case len(key) == 1 && key[0] >= 'a' && key[0] <= 'z':
		hk.VK, key = uint32(key[0]-'a'+'A'), strings.ToUpper(key)
	case len(key) == 1 && key[0] >= '0' && key[0] <= '9':
		hk.VK = uint32(key[0])
	case len(key) >= 2 && key[0] == 'f':
		n, err := strconv.Atoi(key[1:])
		if err != nil || n < 1 || n > 24 || key[1] == '0' {
			return hotkey{}, false, fmt.Errorf("%q: unknown key %q", s, key)
		}
		hk.VK, key, fkey = uint32(0x70+n-1), "F"+key[1:], true
	default:
		k, ok := namedKeys[key]
		if !ok {
			return hotkey{}, false, fmt.Errorf("%q: unknown key %q", s, key)
		}
		hk.VK, key = k.vk, k.name
	}
	if !fkey && hk.Mods&^modShift == 0 {
		return hotkey{}, false, fmt.Errorf("%q needs ctrl, alt or win, or it would fire while typing", s)
	}
	hk.Name = strings.Join(append(names, key), "+")
	return hk, true, nil
}

// copySource remembers what plays now, so the shortcut can build the line at any moment.
type copySource struct {
	mu     sync.Mutex
	info   npInfo
	readAt time.Time
	ok     bool
}

// Set stores what plays (ok = false: nothing plays here).
func (c *copySource) Set(info npInfo, ok bool, now time.Time) {
	c.mu.Lock()
	c.info, c.ok, c.readAt = info, ok, now
	c.mu.Unlock()
}

// Line is the line to copy: this PC's music with the elapsed time brought up to now,
// otherwise the other PC's line from serverFile (when set and up to date).
func (c *copySource) Line(format, serverFile string, now time.Time) string {
	c.mu.Lock()
	info, ok, readAt := c.info, c.ok, c.readAt
	c.mu.Unlock()
	if ok && now.Sub(readAt) < 10*time.Second { // older means the poller is stuck: don't trust it
		if d := now.Sub(readAt).Milliseconds(); d > 0 {
			info.PosMs += d
			if info.DurMs > 0 && info.PosMs > info.DurMs {
				info.PosMs = info.DurMs
			}
		}
		if line := npFormatLine(info, format); line != "" {
			return line
		}
	}
	if serverFile != "" {
		if line, ok := readNPFile(serverFile, now); ok {
			return line
		}
	}
	return ""
}
