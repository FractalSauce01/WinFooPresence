//go:build windows

package app

import (
	"syscall"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")

	pFindWindowW              = user32.NewProc("FindWindowW")
	pSendMessageW             = user32.NewProc("SendMessageW")
	pSendMessageTimeoutW      = user32.NewProc("SendMessageTimeoutW")
	pGetWindowTextW           = user32.NewProc("GetWindowTextW")
	pGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	pRegisterClassExW         = user32.NewProc("RegisterClassExW")
	pCreateWindowExW          = user32.NewProc("CreateWindowExW")
	pDefWindowProcW           = user32.NewProc("DefWindowProcW")
	pGetMessageW              = user32.NewProc("GetMessageW")
	pTranslateMessage         = user32.NewProc("TranslateMessage")
	pDispatchMessageW         = user32.NewProc("DispatchMessageW")
	pPostQuitMessage          = user32.NewProc("PostQuitMessage")
	pPostMessageW             = user32.NewProc("PostMessageW")
	pLoadIconW                = user32.NewProc("LoadIconW")
	pCreatePopupMenu          = user32.NewProc("CreatePopupMenu")
	pAppendMenuW              = user32.NewProc("AppendMenuW")
	pTrackPopupMenu           = user32.NewProc("TrackPopupMenu")
	pDestroyMenu              = user32.NewProc("DestroyMenu")
	pGetCursorPos             = user32.NewProc("GetCursorPos")
	pSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	pMessageBoxW              = user32.NewProc("MessageBoxW")
	pRegisterWindowMessageW   = user32.NewProc("RegisterWindowMessageW")
	pDestroyWindow            = user32.NewProc("DestroyWindow")
	pSetProcessDPIAware       = user32.NewProc("SetProcessDPIAware")
	pGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
	pCreateIconFromResourceEx = user32.NewProc("CreateIconFromResourceEx")

	pOpenProcess        = kernel32.NewProc("OpenProcess")
	pCloseHandle        = kernel32.NewProc("CloseHandle")
	pReadProcessMemory  = kernel32.NewProc("ReadProcessMemory")
	pWriteProcessMemory = kernel32.NewProc("WriteProcessMemory")
	pVirtualAllocEx     = kernel32.NewProc("VirtualAllocEx")
	pVirtualFreeEx      = kernel32.NewProc("VirtualFreeEx")
	pPeekNamedPipe      = kernel32.NewProc("PeekNamedPipe")
	pCreateMutexW       = kernel32.NewProc("CreateMutexW")
	pGetModuleHandleW   = kernel32.NewProc("GetModuleHandleW")

	pShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")
	pExtractIconW     = shell32.NewProc("ExtractIconW")
)

const (
	wmUser          = 0x0400
	wmApp           = 0x8000
	wmCommand       = 0x0111
	wmClose         = 0x0010
	wmDestroy       = 0x0002
	wmRButtonUp     = 0x0205
	wmLButtonUp     = 0x0202
	wmContextMenu   = 0x007B
	smtoAbortIfHung = 0x0002
	smtoBlock       = 0x0001

	processVMOperation      = 0x0008
	processVMRead           = 0x0010
	processVMWrite          = 0x0020
	processQueryInformation = 0x0400

	memCommit     = 0x1000
	memReserve    = 0x2000
	memRelease    = 0x8000
	pageReadWrite = 0x04

	errorAlreadyExists = 183
)

func utf16Ptr(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func messageBox(title, text string, flags uintptr) {
	pMessageBoxW.Call(0, uintptr(unsafe.Pointer(utf16Ptr(text))), uintptr(unsafe.Pointer(utf16Ptr(title))), flags)
}

// sendMsg uses a timeout so a hung Winamp can never freeze this app.
func sendMsg(hwnd, msg, wparam, lparam uintptr) (uintptr, bool) {
	var result uintptr
	r, _, _ := pSendMessageTimeoutW.Call(hwnd, msg, wparam, lparam,
		smtoAbortIfHung|smtoBlock, 2000, uintptr(unsafe.Pointer(&result)))
	return result, r != 0
}

// loadNoteIcon makes the tray icon from the embedded music note, in the size
// Windows uses for small icons; falls back to the standard icon.
func loadNoteIcon() uintptr {
	want, _, _ := pGetSystemMetrics.Call(49) // SM_CXSMICON
	if want == 0 {
		want = 16
	}
	if list, err := parseICO(noteICO); err == nil {
		if e, ok := pickIcon(list, int(want)); ok {
			h, _, _ := pCreateIconFromResourceEx.Call(uintptr(unsafe.Pointer(&e.data[0])), uintptr(len(e.data)),
				1, 0x00030000, want, want, 0)
			if h != 0 {
				return h
			}
		}
	}
	h, _, _ := pLoadIconW.Call(0, 32512)
	return h
}
