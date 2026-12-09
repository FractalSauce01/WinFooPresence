//go:build windows

package app

// The settings window: a plain Win32 window that edits settings.ini. settings.ini stays
// the only place the settings live; the window reads it, and Save writes the changed
// values back into it (comments and layout stay) and restarts the program.

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var (
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	comctl32 = syscall.NewLazyDLL("comctl32.dll")

	pSetWindowTextW         = user32.NewProc("SetWindowTextW")
	pGetWindowTextLengthW   = user32.NewProc("GetWindowTextLengthW")
	pEnableWindow           = user32.NewProc("EnableWindow")
	pShowWindow             = user32.NewProc("ShowWindow")
	pSetFocus               = user32.NewProc("SetFocus")
	pIsDialogMessageW       = user32.NewProc("IsDialogMessageW")
	pAdjustWindowRectEx     = user32.NewProc("AdjustWindowRectEx")
	pGetDC                  = user32.NewProc("GetDC")
	pReleaseDC              = user32.NewProc("ReleaseDC")
	pLoadCursorW            = user32.NewProc("LoadCursorW")
	pGetDeviceCaps          = gdi32.NewProc("GetDeviceCaps")
	pCreateFontW            = gdi32.NewProc("CreateFontW")
	pDeleteObject           = gdi32.NewProc("DeleteObject")
	pInitCommonControlsEx   = comctl32.NewProc("InitCommonControlsEx")
	pShellExecuteW          = shell32.NewProc("ShellExecuteW")
	settingsWndProcCallback = syscall.NewCallback(settingsWndProc)
)

const (
	wsOverlapped  = 0x00000000
	wsCaption     = 0x00C00000
	wsSysMenu     = 0x00080000
	wsMinimizeBox = 0x00020000
	wsChild       = 0x40000000
	wsVisible     = 0x10000000
	wsTabStop     = 0x00010000
	wsVScroll     = 0x00200000
	wsExClient    = 0x00000200

	esAutoHScroll = 0x0080
	esPassword    = 0x0020
	esNumber      = 0x2000

	cbsDropDownList = 0x0003
	cbAddString     = 0x0143
	cbSetCurSel     = 0x014E
	cbGetCurSel     = 0x0147

	bsGroupBox      = 0x0007
	bsAutoCheckBox  = 0x0003
	bsPushButton    = 0x0000
	bsDefPushButton = 0x0001
	bmGetCheck      = 0x00F0
	bmSetCheck      = 0x00F1

	wmSetFont      = 0x0030
	emSetCueBanner = 0x1501
	hkmSetHotkey   = 0x0401
	hkmGetHotkey   = 0x0402
	hotkeyfShift   = 0x01
	hotkeyfControl = 0x02
	hotkeyfAlt     = 0x04

	idOK     = 1 // Save (also Enter)
	idCancel = 2 // Cancel (also Esc)
	idHelp   = 3
	idToggle = 100 // checkboxes that switch other fields on and off

	mbIconWarning = 0x30
)

// settingsForm is the open settings window (one at a time).
type settingsForm struct {
	hwnd     uintptr
	font     uintptr
	dpi      int
	firstRun bool // opened on first start: Save continues starting instead of restarting
	saved    bool
	ini      map[string]string // settings.ini as it was when the window opened

	edits   map[string]uintptr // text fields by setting name
	combos  map[string]comboField
	checks  map[string]uintptr // browser, np, np_copy_hotkey (on/off)
	covers  map[string]uintptr // album_covers checkboxes by source
	hotkey  uintptr            // key-capture box for np_copy_hotkey
	hkOrig  string             // np_copy_hotkey as set in settings.ini
	hkShown uintptr            // what the box showed at the start (a win+ shortcut can't be shown)
}

type comboField struct {
	hwnd    uintptr
	options []comboOption
}

type comboOption struct{ label, value string }

var (
	form              *settingsForm
	settingsClassDone bool
	trayHwnd          uintptr
)

var coverSourceNames = []struct{ key, label string }{
	{"discogs", "Discogs"}, {"musicbrainz", "MusicBrainz"}, {"deezer", "Deezer"}, {"itunes", "iTunes"},
}

func (f *settingsForm) px(v int) int { return v * f.dpi / 96 }

// child makes a control and gives it the window's font.
func (f *settingsForm) child(class, text string, style uint32, exStyle uint32, x, y, w, h int, id int) uintptr {
	hwnd, _, _ := pCreateWindowExW.Call(uintptr(exStyle), uintptr(unsafe.Pointer(utf16Ptr(class))),
		uintptr(unsafe.Pointer(utf16Ptr(text))), uintptr(wsChild|wsVisible|style),
		uintptr(f.px(x)), uintptr(f.px(y)), uintptr(f.px(w)), uintptr(f.px(h)), f.hwnd, uintptr(id), 0, 0)
	pSendMessageW.Call(hwnd, wmSetFont, f.font, 1)
	return hwnd
}

// Layout, in pixels at 100% scaling.
const (
	colW    = 430 // a column's group box
	labelW  = 128
	fieldX  = 148 // from the group's left edge
	rowStep = 30
	rowH    = 23
)

// group is a group box being filled, row by row.
type group struct {
	f    *settingsForm
	x, y int // top-left of the box
	row  int // y of the next row
	box  uintptr
}

func (f *settingsForm) group(title string, x, y int) *group {
	g := &group{f: f, x: x, y: y, row: y + 24}
	g.box = f.child("BUTTON", title, bsGroupBox, 0, x, y, colW, 10, 0)
	return g
}

// end sizes the box to its rows and returns the y below it.
func (g *group) end() int {
	h := g.row - g.y + 4
	pSetWindowPos(g.box, g.f.px(g.x), g.f.px(g.y), g.f.px(colW), g.f.px(h))
	return g.y + h + 10
}

func (g *group) label(text string) {
	g.f.child("STATIC", text, 0, 0, g.x+12, g.row+4, labelW, rowH-4, 0)
}

func (g *group) edit(key, label, cue string, extra uint32) {
	g.label(label)
	h := g.f.child("EDIT", g.f.ini[key], wsTabStop|esAutoHScroll|extra, wsExClient, g.x+fieldX, g.row, colW-fieldX-12, rowH, 0)
	if cue != "" {
		pSendMessageW.Call(h, emSetCueBanner, 0, uintptr(unsafe.Pointer(utf16Ptr(cue))))
	}
	g.f.edits[key] = h
	g.row += rowStep
}

func (g *group) combo(key, label string, current string, options []comboOption) {
	g.label(label)
	h := g.f.child("COMBOBOX", "", wsTabStop|wsVScroll|cbsDropDownList, 0, g.x+fieldX, g.row, colW-fieldX-12, 200, 0)
	sel := 0
	for i, o := range options {
		pSendMessageW.Call(h, cbAddString, 0, uintptr(unsafe.Pointer(utf16Ptr(o.label))))
		if o.value == current {
			sel = i
		}
	}
	pSendMessageW.Call(h, cbSetCurSel, uintptr(sel), 0)
	g.f.combos[key] = comboField{h, options}
	g.row += rowStep
}

func (g *group) check(key, label, text string, on bool) uintptr {
	if label != "" {
		g.label(label)
	}
	h := g.f.child("BUTTON", text, wsTabStop|bsAutoCheckBox, 0, g.x+fieldX, g.row+1, colW-fieldX-12, rowH-2, idToggle)
	if on {
		pSendMessageW.Call(h, bmSetCheck, 1, 0)
	}
	if key != "" {
		g.f.checks[key] = h
	}
	g.row += rowStep
	return h
}

var pSetWindowPosProc = user32.NewProc("SetWindowPos")

func pSetWindowPos(hwnd uintptr, x, y, w, h int) {
	const swpNoZOrder, swpNoActivate = 0x0004, 0x0010
	pSetWindowPosProc.Call(hwnd, 0, uintptr(x), uintptr(y), uintptr(w), uintptr(h), swpNoZOrder|swpNoActivate)
}

func onOff(v string) bool { return strings.EqualFold(strings.TrimSpace(v), "on") }

// openSettings shows the settings window, or brings it to the front when it's open.
func openSettings(firstRun bool) {
	if form != nil {
		pShowWindow.Call(form.hwnd, 9) // SW_RESTORE
		pSetForegroundWindow.Call(form.hwnd)
		return
	}
	data, _ := os.ReadFile(filepath.Join(exeDir(), "settings.ini"))
	f := &settingsForm{
		firstRun: firstRun,
		ini:      parseSettings(string(data)),
		edits:    map[string]uintptr{},
		combos:   map[string]comboField{},
		checks:   map[string]uintptr{},
		covers:   map[string]uintptr{},
		dpi:      96,
	}
	if dc, _, _ := pGetDC.Call(0); dc != 0 {
		if d, _, _ := pGetDeviceCaps.Call(dc, 90); d > 0 { // LOGPIXELSY
			f.dpi = int(d)
		}
		pReleaseDC.Call(0, dc)
	}
	icc := struct{ size, icc uint32 }{8, 0x40} // ICC_HOTKEY_CLASS
	pInitCommonControlsEx.Call(uintptr(unsafe.Pointer(&icc)))

	hInst, _, _ := pGetModuleHandleW.Call(0)
	className := utf16Ptr(appName + "Settings")
	if !settingsClassDone {
		cursor, _, _ := pLoadCursorW.Call(0, 32512) // IDC_ARROW
		wc := wndClassEx{
			lpfnWndProc:   settingsWndProcCallback,
			hInstance:     hInst,
			hIcon:         loadNoteIcon(),
			hCursor:       cursor,
			hbrBackground: 16, // COLOR_BTNFACE + 1
			lpszClassName: className,
		}
		wc.cbSize = uint32(unsafe.Sizeof(wc))
		if r, _, e := pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
			log.Println("Settings window:", e)
			messageBox(appName, "The settings window could not open. Edit settings.ini next to "+appName+".exe instead.", mbIconError)
			return
		}
		settingsClassDone = true
	}
	style := uint32(wsOverlapped | wsCaption | wsSysMenu | wsMinimizeBox)
	hwnd, _, e := pCreateWindowExW.Call(0, uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(utf16Ptr(appName+" settings"))), uintptr(style),
		0, 0, 100, 100, 0, 0, hInst, 0)
	if hwnd == 0 {
		log.Println("Settings window:", e)
		messageBox(appName, "The settings window could not open. Edit settings.ini next to "+appName+".exe instead.", mbIconError)
		return
	}
	f.hwnd = hwnd
	form = f
	h, _, _ := pCreateFontW.Call(uintptr(int32(-f.px(12))), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0,
		uintptr(unsafe.Pointer(utf16Ptr("Segoe UI"))))
	f.font = h

	w, hgt := f.build()

	// Size the window to its contents and center it.
	rect := struct{ l, t, r, b int32 }{0, 0, int32(f.px(w)), int32(f.px(hgt))}
	pAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&rect)), uintptr(style), 0, 0)
	ww, wh := int(rect.r-rect.l), int(rect.b-rect.t)
	sw, _, _ := pGetSystemMetrics.Call(0)
	sh, _, _ := pGetSystemMetrics.Call(1)
	x, y := (int(sw)-ww)/2, (int(sh)-wh)/2
	if y < 0 {
		y = 0
	}
	pSetWindowPosProc.Call(hwnd, 0, uintptr(x), uintptr(y), uintptr(ww), uintptr(wh), 0x0004)

	// The copy shortcut would catch its own keys in the key-capture box: pause it.
	if trayHwnd != 0 && copyCfg.hotkeyOn {
		pUnregisterHotKey.Call(trayHwnd, copyHotkeyID)
	}
	f.updateEnabled()
	pShowWindow.Call(hwnd, 5) // SW_SHOW
	pSetForegroundWindow.Call(hwnd)
	if firstRun {
		pSetFocus.Call(f.edits["client_id"])
	}
	log.Println("Settings window opened")
}

// build makes the controls and returns the client size (at 100%).
func (f *settingsForm) build() (int, int) {
	ini := f.ini
	leftX, rightX := 12, 12+colW+12

	// Left column: Discord, music player, album covers, browser.
	g := f.group("Discord", leftX, 10)
	g.edit("client_id", "Application ID:", "your Discord Application ID", esNumber)
	ml, _ := parseMemberList(ini["member_list"])
	g.combo("member_list", "Member list shows:", ml, []comboOption{
		{"The app name", memberListAppName}, {"The artist", memberListArtist},
		{"Artist - title", memberListArtistAndTitle}})
	y := g.end()
	if edition.both() {
		g = f.group("Music player", leftX, y)
		p, _ := parsePlayer(ini["player"])
		g.combo("player", "Player:", p, []comboOption{{"Winamp", playerWinamp}, {"foobar2000", playerFoobar}})
		y = g.end()
	}
	g = f.group("Album covers", leftX, y)
	g.label("Look up covers on:")
	names, _ := parseCoverSources(ini["album_covers"])
	on := map[string]bool{}
	for _, n := range names {
		on[n] = true
	}
	for i, s := range coverSourceNames {
		cx := g.x + fieldX + (i%2)*130
		cy := g.row + (i/2)*(rowStep-6)
		h := f.child("BUTTON", s.label, wsTabStop|bsAutoCheckBox, 0, cx, cy+1, 125, rowH-2, idToggle)
		if on[s.key] {
			pSendMessageW.Call(h, bmSetCheck, 1, 0)
		}
		f.covers[s.key] = h
	}
	g.row += 2*rowStep - 6
	g.edit("discogs_token", "Discogs token:", "needed for Discogs (kept private)", esPassword)
	y = g.end()

	g = f.group("Browser (YouTube, SoundCloud, Mixcloud)", leftX, y)
	g.check("browser", "Browser:", "On (needs the Connector extension)", onOff(ini["browser"]))
	g.edit("browser_key", "Browser key:", "12+ characters, same as in the extension", esPassword)
	g.edit("browser_port", "Port:", "47863", esNumber)
	if f.ini["browser_port"] == "" {
		pSetWindowTextW.Call(f.edits["browser_port"], uintptr(unsafe.Pointer(utf16Ptr("47863"))))
	}
	leftEnd := g.end()

	// Right column: /np and the copy shortcut.
	title := "/np"
	if mircEnabled {
		title = "mIRC /np"
	}
	g = f.group(title, rightX, 10)
	g.check("np", "/np file:", "Keep nowplaying.txt up to date", onOff(ini["np"]))
	g.edit("np_file", "File:", "empty = next to this program", 0)
	g.edit("np_server_file", "Other PC's file:", "empty = only this PC", 0)
	if mircEnabled {
		pref := "this_pc"
		if strings.EqualFold(ini["np_prefer"], "server") {
			pref = "server"
		}
		g.combo("np_prefer", "When both play:", pref, []comboOption{{"Show this PC's music", "this_pc"}, {"Show the other PC's music", "server"}})
	}
	g.edit("np_format", "Line format:", "empty = the standard line", 0)
	y = g.end()

	g = f.group("Copy shortcut", rightX, y)
	raw, present := ini["np_copy_hotkey"]
	if !present {
		raw = defaultCopyHotkey
	}
	hk, hkOn, err := parseHotkey(raw)
	if err != nil || !hkOn {
		hk, _, _ = parseHotkey(defaultCopyHotkey) // shown, ready for when it's switched on
	}
	f.hkOrig = strings.TrimSpace(raw)
	g.check("np_copy_hotkey", "Shortcut:", "On: copies the now-playing line", err == nil && hkOn)
	g.label("Keys:")
	f.hotkey = f.child("msctls_hotkey32", "", wsTabStop, wsExClient, g.x+fieldX, g.row, 120, rowH, 0)
	var flags uintptr
	if hk.Mods&modShift != 0 {
		flags |= hotkeyfShift
	}
	if hk.Mods&modControl != 0 {
		flags |= hotkeyfControl
	}
	if hk.Mods&modAlt != 0 {
		flags |= hotkeyfAlt
	}
	f.hkShown = uintptr(hk.VK&0xFF) | flags<<8
	pSendMessageW.Call(f.hotkey, hkmSetHotkey, f.hkShown, 0)
	f.child("STATIC", "click and press keys", 0, 0, g.x+fieldX+128, g.row+4, colW-fieldX-12-128, rowH-4, 0)
	g.row += rowStep
	g.edit("np_copy_format", "Copied line:", "empty = the same as the line format", 0)
	rightEnd := g.end()

	bottom := leftEnd
	if rightEnd > bottom {
		bottom = rightEnd
	}
	width := rightX + colW + 12
	f.child("BUTTON", "Open the help file", wsTabStop|bsPushButton, 0, 12, bottom+2, 140, 28, idHelp)
	save := "Save and restart"
	if f.firstRun {
		save = "Save and start"
	}
	f.child("BUTTON", save, wsTabStop|bsDefPushButton, 0, width-12-110-8-130, bottom+2, 130, 28, idOK)
	f.child("BUTTON", "Cancel", wsTabStop|bsPushButton, 0, width-12-110, bottom+2, 110, 28, idCancel)
	return width, bottom + 2 + 28 + 12
}

func isChecked(h uintptr) bool {
	r, _, _ := pSendMessageW.Call(h, bmGetCheck, 0, 0)
	return r == 1
}

func enable(h uintptr, on bool) {
	v := uintptr(0)
	if on {
		v = 1
	}
	pEnableWindow.Call(h, v)
}

// updateEnabled greys out the fields that don't apply with the current ticks.
func (f *settingsForm) updateEnabled() {
	enable(f.edits["discogs_token"], isChecked(f.covers["discogs"]))
	b := isChecked(f.checks["browser"])
	enable(f.edits["browser_key"], b)
	enable(f.edits["browser_port"], b)
	np := isChecked(f.checks["np"])
	enable(f.edits["np_file"], np)
	if c, ok := f.combos["np_prefer"]; ok {
		enable(c.hwnd, np)
	}
	enable(f.hotkey, isChecked(f.checks["np_copy_hotkey"]))
}

func controlText(h uintptr) string {
	n, _, _ := pGetWindowTextLengthW.Call(h)
	buf := make([]uint16, n+1)
	pGetWindowTextW.Call(h, uintptr(unsafe.Pointer(&buf[0])), n+1)
	return syscall.UTF16ToString(buf)
}

// values reads the window into settings.ini values; hotkeyProblem is set when the
// key-capture box holds no usable shortcut.
func (f *settingsForm) values() (map[string]string, string) {
	v := map[string]string{}
	for k, h := range f.edits {
		v[k] = strings.TrimSpace(controlText(h))
	}
	for k, c := range f.combos {
		sel, _, _ := pSendMessageW.Call(c.hwnd, cbGetCurSel, 0, 0)
		if int(sel) >= 0 && int(sel) < len(c.options) {
			v[k] = c.options[sel].value
		}
	}
	for _, k := range []string{"browser", "np"} {
		v[k] = map[bool]string{true: "on", false: "off"}[isChecked(f.checks[k])]
	}
	var ticked []string
	for _, s := range coverSourceNames {
		if isChecked(f.covers[s.key]) {
			ticked = append(ticked, s.key)
		}
	}
	v["album_covers"] = coverSourcesValue(ticked, f.ini["album_covers"])

	problem := ""
	if !isChecked(f.checks["np_copy_hotkey"]) {
		v["np_copy_hotkey"] = "off"
	} else {
		word, _, _ := pSendMessageW.Call(f.hotkey, hkmGetHotkey, 0, 0)
		word &= 0xFFFF
		_, wasOn, err := parseHotkey(f.hkOrig)
		switch {
		case word == f.hkShown && wasOn && err == nil:
			v["np_copy_hotkey"] = f.hkOrig // unchanged (keeps a win+ shortcut, which the box can't show)
		case word&0xFF == 0:
			problem = "Click the Keys box and press the shortcut you want, or switch the shortcut off."
		default:
			var mods uint32
			fl := word >> 8
			if fl&hotkeyfShift != 0 {
				mods |= modShift
			}
			if fl&hotkeyfControl != 0 {
				mods |= modControl
			}
			if fl&hotkeyfAlt != 0 {
				mods |= modAlt
			}
			s, ok := hotkeyString(mods, uint32(word&0xFF))
			if !ok {
				problem = "That shortcut can't be used. Use ctrl or alt with a letter, digit or F-key " +
					"(for example Ctrl+Alt+N), or an F-key on its own."
			}
			v["np_copy_hotkey"] = s
		}
	}
	return v, problem
}

func (f *settingsForm) save() {
	v, hkProblem := f.values()
	var msgs []string
	var focus uintptr
	if hkProblem != "" {
		msgs = append(msgs, hkProblem)
		focus = f.hotkey
	}
	for _, p := range validateForm(v, edition) {
		msgs = append(msgs, p.Msg)
		if focus == 0 {
			if h, ok := f.edits[p.Key]; ok {
				focus = h
			}
		}
	}
	if len(msgs) > 0 {
		pMessageBoxW.Call(f.hwnd, uintptr(unsafe.Pointer(utf16Ptr("Please fix this first:\n\n• "+strings.Join(msgs, "\n• ")))),
			uintptr(unsafe.Pointer(utf16Ptr(appName+" settings"))), mbIconWarning)
		if focus != 0 {
			pSetFocus.Call(focus)
		}
		return
	}

	path := filepath.Join(exeDir(), "settings.ini")
	data, err := os.ReadFile(path)
	text := string(data)
	if err != nil {
		text = windowsLines(settingsTemplate(edition))
	}
	cur := parseSettings(text)
	defaults := parseSettings(settingsTemplate(edition))
	changes := map[string]string{}
	keys, _ := templateKeys(edition)
	for _, k := range keys {
		nv, ok := v[k]
		if !ok {
			continue
		}
		c, present := cur[k]
		if !sameSetting(k, c, present, nv, defaults) {
			changes[k] = nv
		}
	}
	if len(changes) > 0 {
		if err := os.WriteFile(path, []byte(updateINI(text, changes, edition)), 0644); err != nil {
			log.Println("Could not save settings.ini:", err)
			pMessageBoxW.Call(f.hwnd, uintptr(unsafe.Pointer(utf16Ptr("Could not save settings.ini:\n"+err.Error()))),
				uintptr(unsafe.Pointer(utf16Ptr(appName+" settings"))), mbIconError)
			return
		}
		var names []string
		for _, k := range keys {
			if _, ok := changes[k]; ok {
				names = append(names, k)
			}
		}
		log.Println("Settings saved:", strings.Join(names, ", "))
	} else {
		log.Println("Settings: nothing changed")
	}
	f.saved = true
	pDestroyWindow.Call(f.hwnd)
	if !f.firstRun && len(changes) > 0 && trayHwnd != 0 {
		log.Println("Restart after saving the settings")
		restarting = true
		quit(trayHwnd)
	}
}

func settingsWndProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	f := form
	if f == nil || f.hwnd != hwnd {
		r, _, _ := pDefWindowProcW.Call(hwnd, msg, wparam, lparam)
		return r
	}
	switch msg {
	case wmCommand:
		switch wparam & 0xFFFF {
		case idOK:
			f.save()
		case idCancel:
			pDestroyWindow.Call(hwnd)
		case idHelp:
			help := filepath.Join(exeDir(), "settings-help.txt")
			pShellExecuteW.Call(hwnd, uintptr(unsafe.Pointer(utf16Ptr("open"))), uintptr(unsafe.Pointer(utf16Ptr(help))), 0, 0, 1)
		case idToggle:
			f.updateEnabled()
		}
		return 0
	case wmClose:
		pDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		if f.font != 0 {
			pDeleteObject.Call(f.font)
		}
		form = nil
		if !f.saved {
			log.Println("Settings window closed without saving")
		}
		// The copy shortcut was paused while the window was open.
		if trayHwnd != 0 && copyCfg.hotkeyOn && !restarting {
			hk := copyCfg.hotkey
			if r, _, _ := pRegisterHotKey.Call(trayHwnd, copyHotkeyID, uintptr(hk.Mods|modNoRepeat), uintptr(hk.VK)); r == 0 {
				log.Println("np_copy_hotkey", hk.Name, "could not be registered again")
			}
		}
		firstRunSaved = f.saved
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, msg, wparam, lparam)
	return r
}

// firstRunSaved: the first-start window was saved (see runFirstStartSettings).
var firstRunSaved bool

// runFirstStartSettings shows the settings window before the program has started and
// waits until it's closed. true = saved.
func runFirstStartSettings() bool {
	firstRunSaved = false
	openSettings(true)
	if form == nil {
		return false
	}
	var m msgT
	for form != nil {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		if dialogMessage(&m) {
			continue
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	return firstRunSaved
}

// dialogMessage lets Tab, Enter and Esc work in the settings window.
func dialogMessage(m *msgT) bool {
	if form == nil {
		return false
	}
	r, _, _ := pIsDialogMessageW.Call(form.hwnd, uintptr(unsafe.Pointer(m)))
	return r != 0
}
