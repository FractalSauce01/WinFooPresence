//go:build windows

package app

import (
	"errors"
	"log"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	pOpenClipboard    = user32.NewProc("OpenClipboard")
	pCloseClipboard   = user32.NewProc("CloseClipboard")
	pEmptyClipboard   = user32.NewProc("EmptyClipboard")
	pSetClipboardData = user32.NewProc("SetClipboardData")
	pRegisterHotKey   = user32.NewProc("RegisterHotKey")
	pUnregisterHotKey = user32.NewProc("UnregisterHotKey")
	pMessageBeep      = user32.NewProc("MessageBeep")
	pGlobalAlloc      = kernel32.NewProc("GlobalAlloc")
	pGlobalFree       = kernel32.NewProc("GlobalFree")
	pGlobalLock       = kernel32.NewProc("GlobalLock")
	pGlobalUnlock     = kernel32.NewProc("GlobalUnlock")
	pRtlMoveMemory    = kernel32.NewProc("RtlMoveMemory")
)

const (
	wmHotkey      = 0x0312
	cfUnicodeText = 13
	gmemMoveable  = 0x0002
	mbBeepWarning = 0x30
	copyHotkeyID  = 1
)

// setClipboardText puts plain text on the clipboard. Another program may hold the
// clipboard for a moment, so it tries a few times.
func setClipboardText(hwnd uintptr, text string) error {
	opened := false
	for i := 0; i < 10; i++ {
		if r, _, _ := pOpenClipboard.Call(hwnd); r != 0 {
			opened = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !opened {
		return errors.New("the clipboard is in use by another program")
	}
	defer pCloseClipboard.Call()
	pEmptyClipboard.Call()
	u := append(utf16.Encode([]rune(text)), 0)
	size := uintptr(len(u) * 2)
	h, _, err := pGlobalAlloc.Call(gmemMoveable, size)
	if h == 0 {
		return err
	}
	p, _, err := pGlobalLock.Call(h)
	if p == 0 {
		pGlobalFree.Call(h)
		return err
	}
	pRtlMoveMemory.Call(p, uintptr(unsafe.Pointer(&u[0])), size)
	pGlobalUnlock.Call(h)
	if r, _, err := pSetClipboardData.Call(cfUnicodeText, h); r == 0 {
		pGlobalFree.Call(h) // the clipboard didn't take it, so it's still ours
		return err
	}
	return nil
}

// copyNowPlaying copies the current line; a warning beep when nothing plays.
func copyNowPlaying(hwnd uintptr) {
	line := nowPlaying.Line(copyCfg.format, copyCfg.serverFile, time.Now())
	if line == "" {
		log.Println("Copy now playing: nothing is playing")
		pMessageBeep.Call(mbBeepWarning)
		return
	}
	if err := setClipboardText(hwnd, line); err != nil {
		log.Println("Copy now playing failed:", err)
		pMessageBeep.Call(mbBeepWarning)
		return
	}
	log.Println("Copied:", line)
}

// registerCopyHotkey sets up the shortcut on the tray window.
func registerCopyHotkey(hwnd uintptr) {
	hk := copyCfg.hotkey
	if !copyCfg.hotkeyOn {
		log.Println("np_copy_hotkey = off")
		return
	}
	if r, _, _ := pRegisterHotKey.Call(hwnd, copyHotkeyID, uintptr(hk.Mods|modNoRepeat), uintptr(hk.VK)); r == 0 {
		log.Println("np_copy_hotkey", hk.Name, "could not be registered: another program uses it")
		messageBox(appName, hk.Name+" is already used by another program, so the copy shortcut is off.\n\n"+
			"Pick another np_copy_hotkey in settings.ini and Restart from the tray icon. "+
			"\"Copy now playing\" in the tray menu still works.", mbIconInfo)
		copyCfg.hotkeyOn = false
		return
	}
	log.Println("np_copy_hotkey =", hk.Name)
}
