//go:build windows

package app

// Reads what foobar2000 is playing from its main window title.

import (
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	pEnumWindows                = user32.NewProc("EnumWindows")
	pGetClassNameW              = user32.NewProc("GetClassNameW")
	pGetWindow                  = user32.NewProc("GetWindow")
	pIsWindow                   = user32.NewProc("IsWindow")
	pQueryFullProcessImageNameW = kernel32.NewProc("QueryFullProcessImageNameW")
)

const (
	gwOwner                        = 4
	processQueryLimitedInformation = 0x1000
	foobarMainClass                = "{97E27FAA-C0B3-4b8e-A693-ED7881E99FC1}" // Default UI main window
)

type foobarReader struct {
	hwnd  uintptr
	clock elapsedClock
	isFb  map[uint32]bool // process id -> is foobar2000.exe
}

// enumState is shared with the EnumWindows callback (made once; Windows callbacks are limited).
var (
	enumFound  []uintptr
	enumReader *foobarReader
	enumCb     = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		var pid uint32
		pGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if pid != 0 && enumReader.isFoobarPid(pid) {
			if owner, _, _ := pGetWindow.Call(hwnd, gwOwner); owner == 0 {
				enumFound = append(enumFound, hwnd)
			}
		}
		return 1
	})
)

func (f *foobarReader) isFoobarPid(pid uint32) bool {
	if v, ok := f.isFb[pid]; ok {
		return v
	}
	v := false
	if h, _, _ := pOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid)); h != 0 {
		buf := make([]uint16, 1024)
		size := uint32(len(buf))
		if r, _, _ := pQueryFullProcessImageNameW.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r != 0 {
			name := filepath.Base(syscall.UTF16ToString(buf[:size]))
			v = strings.EqualFold(name, "foobar2000.exe")
		}
		pCloseHandle.Call(h)
	}
	f.isFb[pid] = v
	return v
}

func className(hwnd uintptr) string {
	buf := make([]uint16, 256)
	n, _, _ := pGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf[:n])
}

// findWindow looks for foobar2000's main window (it may be hidden in the tray).
func (f *foobarReader) findWindow() uintptr {
	if f.hwnd != 0 {
		if ok, _, _ := pIsWindow.Call(f.hwnd); ok != 0 {
			return f.hwnd
		}
		f.hwnd = 0
	}
	if f.isFb == nil || len(f.isFb) > 500 {
		f.isFb = map[uint32]bool{}
	}
	enumFound, enumReader = nil, f
	pEnumWindows.Call(enumCb, 0)
	var best uintptr
	for _, h := range enumFound {
		cls := className(h)
		if cls == foobarMainClass {
			best = h
			break
		}
		if best == 0 && cls != "#32770" && windowText(h) != "" { // skip dialogs
			best = h
		}
	}
	enumFound, enumReader = nil, nil
	// Only remember a sure match; otherwise search again next time.
	if best != 0 && className(best) == foobarMainClass {
		f.hwnd = best
	}
	return best
}

func (f *foobarReader) release() {}

func (f *foobarReader) Read() Status {
	hwnd := f.findWindow()
	if hwnd == 0 {
		f.clock.Update(time.Now(), 0, Track{})
		return Status{}
	}
	fi := parseFoobarTitle(windowText(hwnd))
	pos := f.clock.Update(time.Now(), fi.state, fi.track)
	return Status{Running: true, State: fi.state, PosMs: pos, Track: fi.track, Source: "foobar2000 window title",
		Album: fi.album, DurMs: fi.durMs, Bitrate: fi.bitrate, Type: fi.codec}
}
