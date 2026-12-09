//go:build windows

package app

// Reads what Winamp is playing, from outside Winamp, using Winamp's own IPC messages.

import (
	"encoding/binary"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

const (
	ipcIsPlaying           = 104  // 1 playing, 3 paused, 0 stopped
	ipcGetOutputTime       = 105  // wParam 0: position in ms
	ipcGetListPos          = 125  // current playlist index
	ipcGetInfo             = 126  // wParam 1: bitrate in kbps of the playing song
	ipcGetPlaylistTitleW   = 213  // wParam index -> wchar_t* in Winamp's memory
	ipcGetPlaylistFileW    = 214  // wParam index -> wchar_t* in Winamp's memory
	ipcGetExtendedFileInfo = 3026 // W version, Winamp 5.13+, struct pointer in wParam

	// Layout of our scratch block inside Winamp's memory (32-bit pointers).
	remoteSize      = 16384
	offStruct       = 0
	offMeta         = 64
	offRet          = 128
	retChars        = 1024
	offFile         = 4096
	maxFileChars    = 4096
	remoteReadLimit = 4096 // max characters to read for one string
)

// Status is one snapshot of Winamp.
type Status struct {
	Running bool
	State   int // 0 stopped, 1 playing, 3 paused
	PosMs   int64
	File    string
	Track   Track
	Source  string // where the names came from, for the log

	Album       string // for cover lookup and /np
	AlbumArtist string
	DurMs       int64 // total length, 0 = unknown

	Bitrate int    // kbps, 0 = unknown (for /np)
	Type    string // FLAC, MP3, ...; "" = take it from File
}

type winampReader struct {
	lastFile   string // tags are only read again when the file changes
	lastStatus Status
	pid        uint32
	hProc      uintptr
	remote     uintptr
	lastErr    string
}

func (w *winampReader) release() {
	if w.hProc != 0 {
		if w.remote != 0 {
			pVirtualFreeEx.Call(w.hProc, w.remote, 0, memRelease)
		}
		pCloseHandle.Call(w.hProc)
	}
	w.pid, w.hProc, w.remote = 0, 0, 0
}

// attach opens Winamp's process so we can read strings from it.
func (w *winampReader) attach(hwnd uintptr) bool {
	var pid uint32
	pGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return false
	}
	if pid == w.pid && w.hProc != 0 {
		return true
	}
	w.release()
	h, _, err := pOpenProcess.Call(processVMOperation|processVMRead|processVMWrite|processQueryInformation, 0, uintptr(pid))
	if h == 0 {
		w.lastErr = "cannot open Winamp process: " + err.Error()
		return false
	}
	w.pid, w.hProc = pid, h
	r, _, _ := pVirtualAllocEx.Call(h, 0, remoteSize, memCommit|memReserve, pageReadWrite)
	w.remote = r // 0 is fine: we then skip tag lookup and use the playlist title
	return true
}

func (w *winampReader) readRemote(addr uintptr, buf []byte) bool {
	var n uintptr
	r, _, _ := pReadProcessMemory.Call(w.hProc, addr, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&n)))
	return r != 0 && int(n) == len(buf)
}

func (w *winampReader) writeRemote(addr uintptr, data []byte) bool {
	var n uintptr
	r, _, _ := pWriteProcessMemory.Call(w.hProc, addr, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), uintptr(unsafe.Pointer(&n)))
	return r != 0 && int(n) == len(data)
}

// readRemoteString reads a NUL-terminated UTF-16 string, page by page.
func (w *winampReader) readRemoteString(addr uintptr) (string, bool) {
	if addr == 0 || w.hProc == 0 {
		return "", false
	}
	var chars []uint16
	for len(chars) < remoteReadLimit {
		chunk := 512
		if toPage := 4096 - int(addr%4096); toPage < chunk {
			chunk = toPage
		}
		chunk &^= 1
		if chunk == 0 {
			chunk = 2
		}
		buf := make([]byte, chunk)
		if !w.readRemote(addr, buf) {
			return "", false
		}
		for i := 0; i+1 < len(buf); i += 2 {
			c := binary.LittleEndian.Uint16(buf[i:])
			if c == 0 {
				return string(utf16.Decode(chars)), true
			}
			chars = append(chars, c)
		}
		addr += uintptr(chunk)
	}
	return string(utf16.Decode(chars)), true
}

func utf16Bytes(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 2*len(u)+2)
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[2*i:], c)
	}
	return b
}

// tag asks Winamp for one tag ("artist", "title") of a file.
func (w *winampReader) tag(hwnd uintptr, file, field string) (string, bool) {
	if w.remote == 0 {
		return "", false
	}
	fb := utf16Bytes(file)
	if len(fb) > maxFileChars*2 {
		return "", false
	}
	meta := w.remote + offMeta
	ret := w.remote + offRet
	fptr := w.remote + offFile
	st := make([]byte, 16)
	binary.LittleEndian.PutUint32(st[0:], uint32(fptr))
	binary.LittleEndian.PutUint32(st[4:], uint32(meta))
	binary.LittleEndian.PutUint32(st[8:], uint32(ret))
	binary.LittleEndian.PutUint32(st[12:], retChars)
	if !w.writeRemote(fptr, fb) || !w.writeRemote(meta, utf16Bytes(field)) ||
		!w.writeRemote(ret, []byte{0, 0}) || !w.writeRemote(w.remote+offStruct, st) {
		return "", false
	}
	r, ok := sendMsg(hwnd, wmUser, w.remote+offStruct, ipcGetExtendedFileInfo)
	if !ok || r != 1 {
		return "", false
	}
	return w.readRemoteString(ret)
}

func windowText(hwnd uintptr) string {
	buf := make([]uint16, 1024)
	n, _, _ := pGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf[:n])
}

// Read takes one snapshot of Winamp.
func (w *winampReader) Read() Status {
	hwnd, _, _ := pFindWindowW.Call(uintptr(unsafe.Pointer(utf16Ptr("Winamp v1.x"))), 0)
	if hwnd == 0 {
		w.release()
		return Status{}
	}
	st := Status{Running: true}
	state, ok := sendMsg(hwnd, wmUser, 0, ipcIsPlaying)
	if !ok {
		st.State = stateUnknown // Winamp busy/hung; keep things as they are
		return st
	}
	st.State = int(int32(state))
	if st.State != statePlaying {
		return st
	}
	pos, _ := sendMsg(hwnd, wmUser, 0, ipcGetOutputTime)
	if p := int32(pos); p > 0 {
		st.PosMs = int64(p)
	}
	if d, ok := sendMsg(hwnd, wmUser, 2, ipcGetOutputTime); ok && int32(d) > 0 {
		st.DurMs = int64(int32(d)) // mode 2 = track length in ms
	}
	if br, ok := sendMsg(hwnd, wmUser, 1, ipcGetInfo); ok && int32(br) > 0 {
		st.Bitrate = int(int32(br))
	}

	// 1) Real tags from the file (most accurate).
	if w.attach(hwnd) {
		idx, _ := sendMsg(hwnd, wmUser, 0, ipcGetListPos)
		if p, ok := sendMsg(hwnd, wmUser, idx, ipcGetPlaylistFileW); ok {
			st.File, _ = w.readRemoteString(p)
		}
		if st.File != "" && st.File == w.lastFile {
			st.Track, st.Source = w.lastStatus.Track, w.lastStatus.Source
			st.Album, st.AlbumArtist = w.lastStatus.Album, w.lastStatus.AlbumArtist
			return st
		}
		if st.File != "" {
			artist, _ := w.tag(hwnd, st.File, "artist")
			title, _ := w.tag(hwnd, st.File, "title")
			if title != "" {
				st.Track = Track{Artist: artist, Title: title}
				st.Source = "tags"
				st.Album, _ = w.tag(hwnd, st.File, "album")
				st.AlbumArtist, _ = w.tag(hwnd, st.File, "albumartist")
				w.lastFile, w.lastStatus = st.File, st
				return st
			}
		}
		// 2) Winamp's playlist title ("Artist - Title").
		if p, ok := sendMsg(hwnd, wmUser, idx, ipcGetPlaylistTitleW); ok {
			if t, ok := w.readRemoteString(p); ok && t != "" {
				st.Track = splitArtistTitle(t)
				st.Source = "playlist title"
				return st
			}
		}
	}
	// 3) Last resort: the window title.
	st.Track = parseWindowTitle(windowText(hwnd))
	st.Source = "window title"
	return st
}
