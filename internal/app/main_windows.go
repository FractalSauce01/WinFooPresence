//go:build windows

package app

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	pollEvery    = 2 * time.Second
	seekSlackMs  = 3000
	trayCallback = wmApp + 1
	cmdQuit      = 1001
	cmdRestart   = 1002
	cmdCopy      = 1003
	cmdSettings  = 1004

	restartFlag = "--restarted"
	cmdStatus   = 1000

	nimAdd     = 0
	nimModify  = 1
	nimDelete  = 2
	nifMessage = 1
	nifIcon    = 2
	nifTip     = 4

	mfString    = 0x0
	mfGrayed    = 0x1
	mfSeparator = 0x800

	tpmRightButton = 0x2
	tpmNoNotify    = 0x80
	tpmReturnCmd   = 0x100

	mbIconInfo  = 0x40
	mbIconError = 0x10
)

func init() { runtime.LockOSThread() } // the tray window must live on one thread

type notifyIconData struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         [16]byte
	hBalloonIcon     uintptr
}

type wndClassEx struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type msgT struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	ptX     int32
	ptY     int32
	private uint32
}

var (
	statusMu    sync.Mutex
	statusText  = "Starting…"
	otherPCText string // what plays on the other PC; see setOtherPC
	nid         notifyIconData
	quitCh      = make(chan struct{})
	doneCh      = make(chan struct{})
	quitOnce    sync.Once
	restarting  bool
	taskbarMsg  uintptr
	edition     Edition // which program this is; set by Run
)

func setStatus(s string) {
	statusMu.Lock()
	changed := s != statusText
	statusText = s
	statusMu.Unlock()
	if !changed {
		return
	}
	log.Println("Status:", s)
	updateTip()
}

// setOtherPC sets what plays on the other PC (np_server_file), shown in the tray menu
// and tooltip while nothing plays here. "" = nothing.
func setOtherPC(s string) {
	statusMu.Lock()
	changed := s != otherPCText
	otherPCText = s
	statusMu.Unlock()
	if !changed {
		return
	}
	if s != "" {
		log.Println("Other PC plays:", s)
	}
	updateTip()
}

func getOtherPC() string {
	statusMu.Lock()
	defer statusMu.Unlock()
	return otherPCText
}

// updateTip shows the status (and the other PC's music) as the tray icon's tooltip.
func updateTip() {
	tip := appName + "\n" + getStatus()
	if o := getOtherPC(); o != "" {
		tip += "\nOther PC: " + o
	}
	u, _ := syscall.UTF16FromString(tip)
	if len(u) > 127 {
		u = append(u[:126], 0)
	}
	var arr [128]uint16
	copy(arr[:], u)
	nid.szTip = arr
	nid.uFlags = nifTip
	pShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func getStatus() string {
	statusMu.Lock()
	defer statusMu.Unlock()
	return statusText
}

func exeDir() string {
	p, err := os.Executable()
	if err != nil {
		return "."
	}
	return filepath.Dir(p)
}

type settings struct {
	clientID     string
	memberList   string
	player       string
	coverSources []string // in order, e.g. discogs, musicbrainz, deezer, itunes
	discogsToken string
	browser      bool
	browserKey   string
	browserPort  int
	np           bool
	npFile       string // where to write the /np line ("" = next to the program)
	npServerFile string // the server's /np file on a shared folder, for the mIRC script and the copy shortcut
	npPreferSrv  bool   // when both play, /np shows the server's music
	npFormat     string // the /np line with {placeholders}; "" = the standard line
	copyHotkey   hotkey // np_copy_hotkey
	copyHotkeyOn bool
	copyFormat   string // the copied line; "" = the same as np_format
}

// The copy shortcut and the tray's "Copy now playing": what plays (set by the poller)
// and the settings it needs (set once at start).
var (
	nowPlaying copySource
	copyCfg    struct {
		hotkey     hotkey
		hotkeyOn   bool
		format     string
		serverFile string
	}
)

func loadSettings() (settings, bool) {
	var s settings
	id, ok := loadClientID()
	if !ok {
		return s, false
	}
	s.clientID = id
	data, _ := os.ReadFile(filepath.Join(exeDir(), "settings.ini"))
	raw := parseSettings(string(data))["member_list"]
	mode, valid := parseMemberList(raw)
	if !valid {
		messageBox(appName, "settings.ini: member_list = "+raw+" is not a valid choice.\n\n"+
			"Use app_name, artist or artist_and_title. For now it uses app_name.", mbIconInfo)
	}
	s.memberList = mode
	log.Println("member_list =", mode)
	rawPlayer := parseSettings(string(data))["player"]
	if p := edition.fixedPlayer(); p != "" {
		// WinampPresence and FoobarPresence read one player, so there is no player setting.
		if rawPlayer != "" {
			log.Println("player = " + rawPlayer + " in settings.ini is ignored: " + appName + " only reads " + playerDisplayName(p))
		}
		s.player = p
	} else {
		p, valid := parsePlayer(rawPlayer)
		if !valid {
			messageBox(appName, "settings.ini: player = "+rawPlayer+" is not a valid choice.\n\n"+
				"Use winamp or foobar2000. For now it uses winamp.", mbIconInfo)
		}
		s.player = p
	}
	log.Println("player =", s.player)
	ini := parseSettings(string(data))
	names, unknown := parseCoverSources(ini["album_covers"])
	if len(unknown) > 0 {
		messageBox(appName, "settings.ini: album_covers contains "+strings.Join(unknown, ", ")+", which is not a known source.\n\n"+
			"Use off, all, or a list of discogs, musicbrainz, deezer, itunes. Unknown words are skipped.", mbIconInfo)
	}
	for _, n := range names {
		if n == "discogs" {
			s.discogsToken = ini["discogs_token"]
			if s.discogsToken == "" {
				messageBox(appName, "settings.ini: album_covers includes discogs, but discogs_token is empty.\n\n"+
					"Paste your Discogs personal access token after discogs_token =. For now Discogs is skipped.", mbIconInfo)
				continue
			}
		}
		s.coverSources = append(s.coverSources, n)
	}
	if len(s.coverSources) == 0 {
		log.Println("album_covers = off")
	} else {
		log.Println("album_covers =", strings.Join(s.coverSources, ", "))
	}
	switch strings.ToLower(ini["browser"]) {
	case "", "off":
	case "on":
		s.browserKey = ini["browser_key"]
		s.browserPort = defaultBrowserPort
		if p := ini["browser_port"]; p != "" {
			if n, err := strconv.Atoi(p); err == nil && n >= 1024 && n <= 65535 {
				s.browserPort = n
			} else {
				messageBox(appName, "settings.ini: browser_port = "+p+" is not valid (use a number from 1024 to 65535).\n\n"+
					"For now "+strconv.Itoa(defaultBrowserPort)+" is used.", mbIconInfo)
			}
		}
		if len(s.browserKey) < minBrowserKeyLen {
			messageBox(appName, "settings.ini: browser = on, but browser_key is missing or shorter than 12 characters.\n\n"+
				"Make up a password of at least 12 characters, put it after browser_key = and enter the same one "+
				"in the extension's options. For now the browser is off.", mbIconInfo)
		} else {
			s.browser = true
		}
	default:
		messageBox(appName, "settings.ini: browser = "+ini["browser"]+" is not a valid choice.\n\n"+
			"Use on or off. For now the browser is off.", mbIconInfo)
	}
	log.Println("browser =", map[bool]string{true: "on", false: "off"}[s.browser])
	switch strings.ToLower(ini["np"]) {
	case "", "off":
	case "on":
		s.np = true
	default:
		messageBox(appName, "settings.ini: np = "+ini["np"]+" is not a valid choice.\n\n"+
			"Use on or off. For now /np is off.", mbIconInfo)
	}
	log.Println("np =", map[bool]string{true: "on", false: "off"}[s.np])
	s.npFile = strings.Trim(ini["np_file"], `"`)
	s.npFormat = strings.TrimSpace(ini["np_format"])

	// The copy shortcut. No np_copy_hotkey line at all (an older settings.ini) = the default.
	rawHotkey, present := ini["np_copy_hotkey"]
	if !present {
		rawHotkey = defaultCopyHotkey
	}
	hk, on, err := parseHotkey(rawHotkey)
	if err != nil {
		messageBox(appName, "settings.ini: np_copy_hotkey = "+rawHotkey+" is not a valid shortcut ("+err.Error()+").\n\n"+
			"Use something like ctrl+alt+n, or off. For now the copy shortcut is off.", mbIconInfo)
	}
	s.copyHotkey, s.copyHotkeyOn = hk, on
	s.copyFormat = strings.TrimSpace(ini["np_copy_format"])

	for _, f := range []struct{ name, value string }{{"np_format", s.npFormat}, {"np_copy_format", s.copyFormat}} {
		if f.value == "" {
			continue
		}
		log.Println(f.name, "=", f.value)
		if unknown := unknownPlaceholders(f.value); len(unknown) > 0 {
			messageBox(appName, "settings.ini: "+f.name+" contains "+strings.Join(unknown, ", ")+
				", which is not a known part, so it is shown as typed.\n\nKnown parts: {"+
				strings.Join(npPlaceholders, "}, {")+"}", mbIconInfo)
		}
	}
	s.npServerFile = strings.Trim(ini["np_server_file"], `"`)
	if !mircEnabled {
		return s, true // np_prefer is only for the mIRC script
	}
	switch strings.ToLower(ini["np_prefer"]) {
	case "", "this_pc":
	case "server":
		s.npPreferSrv = true
	default:
		messageBox(appName, "settings.ini: np_prefer = "+ini["np_prefer"]+" is not a valid choice.\n\n"+
			"Use this_pc or server. For now this_pc is used.", mbIconInfo)
	}
	return s, true
}

// loadClientID reads client_id. On first start (no settings.ini, or no valid client_id
// yet) it creates settings.ini from the template and opens the settings window.
func loadClientID() (string, bool) {
	path := filepath.Join(exeDir(), "settings.ini")
	data, err := os.ReadFile(path)
	created := false
	if err != nil {
		os.WriteFile(path, []byte(windowsLines(settingsTemplate(edition))), 0644)
		log.Println("Created settings.ini")
		created = true
	}
	id := parseSettings(string(data))["client_id"]
	if validClientID(id) {
		return id, true
	}
	if runFirstStartSettings() {
		data, _ = os.ReadFile(path)
		if id = parseSettings(string(data))["client_id"]; validClientID(id) {
			return id, true
		}
	}
	if created {
		messageBox(appName, "I created settings.ini next to "+appName+".exe (settings-help.txt explains everything).\n\n"+
			"Start "+appName+".exe again to fill in the settings, or open settings.ini, paste your Discord "+
			"Application ID after client_id =, save it, and start "+appName+".exe again.", mbIconInfo)
	} else {
		messageBox(appName, "settings.ini has no valid client_id yet.\n\n"+
			"Start "+appName+".exe again to fill in the settings, or paste your Discord Application ID "+
			"(a long number) after client_id = in settings.ini, save, and start "+appName+".exe again.", mbIconError)
	}
	return "", false
}

type musicPlayer interface {
	Read() Status
	release()
}

// poller checks the music player every 2 seconds and keeps Discord in sync.
func poller(cfg settings) {
	defer close(doneCh)
	d := &discordClient{clientID: cfg.clientID}
	var w musicPlayer = &winampReader{}
	if cfg.player == playerFoobar {
		w = &foobarReader{}
	}
	defer w.release()
	name := playerDisplayName(cfg.player)
	var npw *npWriter
	if cfg.np {
		npPath := filepath.Join(exeDir(), "nowplaying.txt")
		if cfg.npFile != "" {
			npPath = cfg.npFile
		}
		log.Println("Writing /np to", npPath)
		if mircEnabled {
			scriptPath := filepath.Join(exeDir(), appName+"-np.mrc")
			script := mircScript(appName, npPath, scriptPath, cfg.npServerFile, cfg.npPreferSrv)
			if err := os.WriteFile(scriptPath, []byte(script), 0644); err != nil {
				log.Println("Could not write the mIRC script:", err)
			}
		}
		npw = &npWriter{path: npPath}
	}
	var hub *browserHub
	if cfg.browser {
		hub = newBrowserHub()
		if ln, err := startBrowserListener(hub, cfg.browserPort, cfg.browserKey); err != nil {
			log.Println("Browser listener could not start:", err)
			messageBox(appName, "The browser connection could not start on port "+strconv.Itoa(cfg.browserPort)+
				":\n"+err.Error()+"\n\nTry another browser_port in settings.ini (and the same port in the extension).", mbIconError)
			hub = nil
		} else {
			defer ln.Close()
			log.Println("Listening for the browser extension on", ln.Addr())
		}
	}
	var covers *coverFinder
	if len(cfg.coverSources) > 0 {
		var srcs []coverSource
		for _, n := range cfg.coverSources {
			switch n {
			case "discogs":
				srcs = append(srcs, newDiscogsSource(cfg.discogsToken))
			case "musicbrainz":
				srcs = append(srcs, newMusicBrainzSource())
			case "deezer":
				srcs = append(srcs, newDeezerSource())
			case "itunes":
				srcs = append(srcs, newItunesSource())
			}
		}
		covers = newCoverFinder(newMultiSource(srcs...), filepath.Join(exeDir(), appName+"-covers.txt"))
	}

	var (
		shown       bool
		curKey      string
		curStartMs  int64
		badCovers   = map[string]bool{} // links Discord refused
		npLastErr   string
		nameRefused bool // Discord refused a custom "Listening to" name
		nextConnect time.Time
		lastConnErr string
	)
	var srv *serverWatcher // the other PC's /np file, shown in the tray when nothing plays here
	if cfg.npServerFile != "" {
		srv = &serverWatcher{path: cfg.npServerFile}
	}
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()

	for {
		// Discord connection
		if !d.Connected() && time.Now().After(nextConnect) {
			if err := d.Connect(); err != nil {
				if err.Error() != lastConnErr {
					log.Println("Discord:", err)
					lastConnErr = err.Error()
				}
				nextConnect = time.Now().Add(15 * time.Second)
			} else {
				log.Println("Connected to Discord")
				lastConnErr = ""
				shown, curKey = false, ""
			}
		}

		st := w.Read()
		if st.State == stateUnknown {
			goto wait
		}
		{
			// What to show: the music player first, the browser only when it isn't playing.
			var (
				show    bool
				track   Track
				posMs   int64
				cover   string
				keyBase string
				source  string
				actName string // "Listening to ..." name; empty = the Discord app's own name
				np      npInfo // for mIRC /np
			)
			musicPlaying := st.Running && st.State == statePlaying && st.Track.Title != ""
			if musicPlaying {
				show, track, posMs, source = true, st.Track, st.PosMs, st.Source
				np = npInfo{Source: name, Artist: st.Track.Artist, Title: st.Track.Title, Album: st.Album, DurMs: st.DurMs,
					Bitrate: st.Bitrate, Type: st.Type}
				if np.Type == "" {
					np.Type = fileType(st.File)
				}
				keyBase = "m\x00" + st.File + "\x00" + st.Track.Key()
				if covers != nil {
					// an empty album artist (or foobar2000, which has none) is handled like "Various"
					q := coverQuery{Artist: st.AlbumArtist, Album: st.Album, Track: st.Track.Artist, Title: st.Track.Title}
					cover, _ = covers.Get(q) // not ready yet: shown on a later round
				}
			} else if hub != nil {
				if bt, ok := hub.Current(); ok {
					show = true
					track = Track{Artist: bt.rep.Artist, Title: bt.rep.Title}
					posMs = bt.PosMs(time.Now())
					source = bt.siteName()
					actName = bt.siteName()
					np = npInfo{Source: bt.siteName(), Artist: track.Artist, Title: track.Title,
						DurMs: int64(bt.rep.Duration * 1000), Link: cleanLink(bt.rep.Link, bt.rep.Site)}
					keyBase = "b\x00" + strconv.Itoa(bt.rep.Tab) + "\x00" + bt.rep.URL + "\x00" + track.Key()
					if usableImage(bt.rep.Artwork) {
						cover = bt.rep.Artwork
					}
				}
			}
			if badCovers[cover] {
				cover = ""
			}
			np.PosMs = posMs
			nowPlaying.Set(np, show, time.Now())
			if srv != nil && !show {
				setOtherPC(srv.Song(time.Now()))
			} else {
				setOtherPC("")
			}
			if npw != nil {
				line, song := "", ""
				if show {
					line, song = npFormatLine(np, cfg.npFormat), npTrackLines(np)
				}
				// Log a write problem once (e.g. the shared folder is unreachable), not every 2 s.
				if err := npw.Update(line, song, time.Now()); err != nil {
					if err.Error() != npLastErr {
						log.Println("Could not write the /np file (will keep trying):", err)
						npLastErr = err.Error()
					}
				} else if npLastErr != "" {
					log.Println("Writing the /np file works again")
					npLastErr = ""
				}
			}

			switch {
			case !d.Connected():
				setStatus("Waiting for Discord to open…")
			case show:
				// set below once Discord has it
			case !st.Running:
				setStatus("Waiting for " + name + "…")
			case st.State == statePaused:
				setStatus(name + " paused (status hidden)")
			default:
				setStatus(name + " stopped (status hidden)")
			}

			if d.Connected() {
				if show {
					start := time.Now().UnixMilli() - posMs
					key := keyBase + "\x00" + cover
					if !shown || key != curKey || absDiff(start, curStartMs) > seekSlackMs {
						if nameRefused {
							actName = ""
						}
						err := d.SetActivity(withName(buildActivity(track, start, cfg.memberList, cover), actName))
						// Never let a name or cover stop the status: try again without them.
						if err != nil && actName != "" && d.Connected() {
							log.Println("Discord refused the custom name, using the app name instead:", err)
							nameRefused = true
							err = d.SetActivity(buildActivity(track, start, cfg.memberList, cover))
						}
						if err != nil && cover != "" && d.Connected() {
							log.Println("Discord refused the cover, showing without it:", err)
							badCovers[cover] = true
							cover = ""
							key = keyBase + "\x00"
							err = d.SetActivity(buildActivity(track, start, cfg.memberList, ""))
						}
						if err != nil {
							log.Println("Update failed:", err)
						} else {
							if !strings.HasPrefix(curKey, keyBase) {
								log.Printf("Now showing: %s (from %s)", track, source)
							}
							shown, curKey, curStartMs = true, key, start
						}
					}
					if shown {
						if strings.HasPrefix(keyBase, "b") {
							setStatus("Listening to: " + track.String() + " (" + source + ")")
						} else {
							setStatus("Listening to: " + track.String())
						}
					}
				} else if shown {
					if err := d.SetActivity(nil); err != nil {
						log.Println("Clear failed:", err)
					}
					shown, curKey = false, ""
				}
			}
		}

	wait:
		select {
		case <-quitCh:
			if npw != nil {
				npw.lastWrite = time.Time{}    // force the write
				npw.Update("", "", time.Now()) // nothing playing once we're gone
			}
			if d.Connected() && shown {
				d.SetActivity(nil)
			}
			d.Close()
			return
		case <-tick.C:
		}
	}
}

func quit(hwnd uintptr) {
	quitOnce.Do(func() {
		close(quitCh)
		select {
		case <-doneCh:
		case <-time.After(3 * time.Second):
		}
		pShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
		pPostQuitMessage.Call(0)
	})
}

func showMenu(hwnd uintptr) {
	menu, _, _ := pCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer pDestroyMenu.Call(menu)
	pAppendMenuW.Call(menu, mfString|mfGrayed, cmdStatus, uintptr(unsafe.Pointer(utf16Ptr(menuText(getStatus())))))
	if o := getOtherPC(); o != "" {
		pAppendMenuW.Call(menu, mfString|mfGrayed, cmdStatus, uintptr(unsafe.Pointer(utf16Ptr(menuText("Other PC: "+o)))))
	}
	pAppendMenuW.Call(menu, mfSeparator, 0, 0)
	copyLabel, copyFlags := "Copy now playing", uintptr(mfString)
	if copyCfg.hotkeyOn {
		copyLabel += "\t" + copyCfg.hotkey.Name
	}
	if nowPlaying.Line(copyCfg.format, copyCfg.serverFile, time.Now()) == "" {
		copyFlags |= mfGrayed
	}
	pAppendMenuW.Call(menu, copyFlags, cmdCopy, uintptr(unsafe.Pointer(utf16Ptr(copyLabel))))
	pAppendMenuW.Call(menu, mfSeparator, 0, 0)
	pAppendMenuW.Call(menu, mfString, cmdSettings, uintptr(unsafe.Pointer(utf16Ptr("Settings…"))))
	pAppendMenuW.Call(menu, mfString, cmdRestart, uintptr(unsafe.Pointer(utf16Ptr("Restart"))))
	pAppendMenuW.Call(menu, mfString, cmdQuit, uintptr(unsafe.Pointer(utf16Ptr("Quit"))))
	var pt struct{ X, Y int32 }
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	pSetForegroundWindow.Call(hwnd)
	cmd, _, _ := pTrackPopupMenu.Call(menu, tpmRightButton|tpmReturnCmd|tpmNoNotify,
		uintptr(pt.X), uintptr(pt.Y), 0, hwnd, 0)
	pPostMessageW.Call(hwnd, 0, 0, 0) // standard trick so the menu closes properly
	switch cmd {
	case cmdCopy:
		copyNowPlaying(hwnd)
	case cmdSettings:
		openSettings(false)
	case cmdQuit:
		quit(hwnd)
	case cmdRestart:
		log.Println("Restart requested")
		restarting = true
		quit(hwnd)
	}
}

func wndProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	switch {
	case msg == wmHotkey && wparam == copyHotkeyID:
		copyNowPlaying(hwnd)
		return 0
	case msg == trayCallback:
		if lparam&0xFFFF == wmRButtonUp || lparam&0xFFFF == wmLButtonUp {
			showMenu(hwnd)
		}
		return 0
	case taskbarMsg != 0 && msg == taskbarMsg: // Explorer restarted: put the icon back
		nid.uFlags = nifMessage | nifIcon | nifTip
		pShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
		return 0
	case msg == wmClose || msg == wmDestroy:
		quit(hwnd)
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, msg, wparam, lparam)
	return r
}

func setupLog() {
	f, err := os.Create(filepath.Join(exeDir(), appName+".log"))
	if err != nil {
		log.SetOutput(os.Stderr)
		return
	}
	log.SetOutput(f)
	log.SetFlags(log.Ldate | log.Ltime)
}

// Run starts the program; each program in cmd/ calls it with its own edition.
func Run(ed Edition) {
	edition, appName = ed, ed.Name
	pSetProcessDPIAware.Call() // sharp tray icon and dialogs on scaled displays
	// Only one copy at a time, and only one of the three programs (they share the mutex).
	// After a Restart, the old copy may need a moment to close, so wait for it.
	tries := 1
	if len(os.Args) > 1 && os.Args[1] == restartFlag {
		tries = 40 // up to 10 seconds
	}
	var mutex uintptr
	for i := 0; ; i++ {
		h, _, err := pCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(utf16Ptr(instanceMutex))))
		if errno, ok := err.(syscall.Errno); !ok || errno != errorAlreadyExists {
			mutex = h
			break
		}
		if h != 0 {
			pCloseHandle.Call(h)
		}
		if i+1 >= tries {
			messageBox(appName, appName+" can't start: WinFooPresence, WinampPresence or FoobarPresence is "+
				"already running (see the icon in the system tray). Only one of them can run at a time.", mbIconInfo)
			return
		}
		time.Sleep(250 * time.Millisecond)
	}

	setupLog()
	// the full explanation of settings.ini, always matching this version
	os.WriteFile(filepath.Join(exeDir(), "settings-help.txt"), []byte(windowsLines(settingsHelp(edition))), 0644)
	cfg, ok := loadSettings()
	if !ok {
		return
	}
	log.Println("Started")

	hInst, _, _ := pGetModuleHandleW.Call(0)
	icon := loadNoteIcon()
	className := utf16Ptr(appName + "Tray")
	wc := wndClassEx{
		lpfnWndProc:   syscall.NewCallback(wndProc),
		hInstance:     hInst,
		hIcon:         icon,
		lpszClassName: className,
	}
	wc.cbSize = uint32(unsafe.Sizeof(wc))
	if r, _, e := pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		messageBox(appName, fmt.Sprint("Could not start: ", e), mbIconError)
		return
	}
	hwnd, _, e := pCreateWindowExW.Call(0, uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(utf16Ptr(appName))), 0, 0, 0, 0, 0, 0, 0, hInst, 0)
	if hwnd == 0 {
		messageBox(appName, fmt.Sprint("Could not start: ", e), mbIconError)
		return
	}
	trayHwnd = hwnd
	taskbarMsg, _, _ = pRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(utf16Ptr("TaskbarCreated"))))

	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = hwnd
	nid.uID = 1
	nid.uFlags = nifMessage | nifIcon | nifTip
	nid.uCallbackMessage = trayCallback
	nid.hIcon = icon
	tip, _ := syscall.UTF16FromString(appName + "\nStarting…")
	copy(nid.szTip[:], tip)
	pShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))

	copyCfg.hotkey, copyCfg.hotkeyOn, copyCfg.serverFile = cfg.copyHotkey, cfg.copyHotkeyOn, cfg.npServerFile
	copyCfg.format = cfg.copyFormat
	if copyCfg.format == "" {
		copyCfg.format = cfg.npFormat
	}
	go poller(cfg)
	registerCopyHotkey(hwnd)

	var m msgT
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		if dialogMessage(&m) { // Tab, Enter and Esc in the settings window
			continue
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	if form != nil {
		pDestroyWindow.Call(form.hwnd)
	}
	pDestroyWindow.Call(hwnd)
	log.Println("Stopped")
	if restarting {
		if mutex != 0 {
			pCloseHandle.Call(mutex)
		}
		if exe, err := os.Executable(); err == nil {
			cmd := exec.Command(exe, restartFlag)
			cmd.Dir = exeDir()
			if err := cmd.Start(); err != nil {
				log.Println("Restart failed:", err)
				messageBox(appName, "Could not restart: "+err.Error(), mbIconError)
			}
		}
	}
}
