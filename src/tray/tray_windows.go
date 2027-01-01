// Package tray shows YourBook's icon next to the clock while it runs, so that
// closing its window doesn't look like the end of it.
package tray

import (
	"context"
	"runtime"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/bclml/yourbook/src/icon"
)

var (
	user  = windows.NewLazySystemDLL("user32.dll")
	shell = windows.NewLazySystemDLL("shell32.dll")

	registerClass   = user.NewProc("RegisterClassExW")
	registerMessage = user.NewProc("RegisterWindowMessageW")
	createWindow    = user.NewProc("CreateWindowExW")
	destroyWindow   = user.NewProc("DestroyWindow")
	defaultProc     = user.NewProc("DefWindowProcW")
	getMessage      = user.NewProc("GetMessageW")
	dispatchMessage = user.NewProc("DispatchMessageW")
	postMessage     = user.NewProc("PostMessageW")
	postQuit        = user.NewProc("PostQuitMessage")
	createMenu      = user.NewProc("CreatePopupMenu")
	appendMenu      = user.NewProc("AppendMenuW")
	trackMenu       = user.NewProc("TrackPopupMenu")
	destroyMenu     = user.NewProc("DestroyMenu")
	cursorPos       = user.NewProc("GetCursorPos")
	setForeground   = user.NewProc("SetForegroundWindow")
	metrics         = user.NewProc("GetSystemMetrics")
	makeIcon        = user.NewProc("CreateIconFromResourceEx")
	notifyIcon      = shell.NewProc("Shell_NotifyIconW")
)

const (
	wmDestroy, wmClose, wmLeftUp, wmRightUp, wmIcon = 0x02, 0x10, 0x202, 0x205, 0x8001

	add, remove                      = 0, 2
	pickOpen, pickBrowser, pickLeave = 1, 2, 3
)

type windowClass struct {
	size, style          uint32
	proc                 uintptr
	classExtra, winExtra int32
	instance             windows.Handle
	icon, cursor, brush  uintptr
	menu, name           *uint16
	small                uintptr
}

type iconData struct {
	size     uint32
	window   uintptr
	id       uint32
	flags    uint32
	callback uint32
	icon     uintptr
	tip      [128]uint16
	state    [2]uint32
	info     [256]uint16
	version  uint32
	title    [64]uint16
	more     uint32
	guid     windows.GUID
	balloon  uintptr
}

var shown atomic.Bool

// Show keeps the icon there until ctx ends. Open is called for a click on it,
// choose when YourBook should be the browser of this computer, and leave when the person ends YourBook.
func Show(ctx context.Context, open, choose, leave func()) {
	if !shown.CompareAndSwap(false, true) {
		return
	}
	runtime.LockOSThread() // windows belong to a thread, and it ends with this one
	defer shown.Store(false)
	name, _ := windows.UTF16PtrFromString("YourBookTray") // it holds no zero
	again, _ := windows.UTF16PtrFromString("TaskbarCreated")
	restarted, _, _ := registerMessage.Call(uintptr(unsafe.Pointer(again)))
	var self windows.Handle
	_ = windows.GetModuleHandleEx(0, nil, &self) // ourselves, always there
	data := iconData{id: 1, flags: 1 | 2 | 4, callback: wmIcon}
	data.size = uint32(unsafe.Sizeof(data))
	wide, _, _ := metrics.Call(49) // the size of a small icon on this screen
	if wide < 16 || wide > 256 {
		wide = 16
	}
	picture := icon.PNG(int(wide))
	data.icon, _, _ = makeIcon.Call(uintptr(unsafe.Pointer(&picture[0])), uintptr(len(picture)), 1, 0x30000, wide, wide, 0)
	copy(data.tip[:], windows.StringToUTF16("YourBook is running"))
	c := windowClass{instance: self, name: name}
	c.proc = windows.NewCallback(func(window uintptr, message uint32, w, l uintptr) uintptr {
		switch {
		case message == wmIcon && l&0xFFFF == wmLeftUp:
			go open()
			return 0
		case message == wmIcon && l&0xFFFF == wmRightUp:
			switch menu(window) {
			case pickOpen:
				go open()
			case pickBrowser:
				go choose()
			case pickLeave:
				go leave()
			}
			return 0
		case restarted != 0 && uintptr(message) == restarted: // the taskbar crashed and is back
			notifyIcon.Call(add, uintptr(unsafe.Pointer(&data)))
			return 0
		case message == wmClose:
			destroyWindow.Call(window)
			return 0
		case message == wmDestroy:
			postQuit.Call(0)
			return 0
		}
		r, _, _ := defaultProc.Call(window, uintptr(message), w, l)
		return r
	})
	c.size = uint32(unsafe.Sizeof(c))
	registerClass.Call(uintptr(unsafe.Pointer(&c)))
	data.window, _, _ = createWindow.Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(name)), 0, 0, 0, 0, 0, 0, 0, 0, 0)
	if data.window == 0 {
		return
	}
	notifyIcon.Call(add, uintptr(unsafe.Pointer(&data)))
	defer notifyIcon.Call(remove, uintptr(unsafe.Pointer(&data)))
	window := data.window
	stop := context.AfterFunc(ctx, func() { postMessage.Call(window, wmClose, 0, 0) })
	defer stop()
	var m struct {
		window         uintptr
		message        uint32
		wParam, lParam uintptr
		time           uint32
		x, y           int32
		private        uint32
	}
	for {
		if more, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(more) <= 0 {
			return
		}
		dispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func menu(window uintptr) uintptr {
	m, _, _ := createMenu.Call()
	defer destroyMenu.Call(m)
	for id, text := range []string{"Open YourBook", "Use as my web browser...", "Stop YourBook"} {
		t, _ := windows.UTF16PtrFromString(text) // it holds no zero
		appendMenu.Call(m, 0, uintptr(id+1), uintptr(unsafe.Pointer(t)))
	}
	var at struct{ x, y int32 }
	cursorPos.Call(uintptr(unsafe.Pointer(&at)))
	setForeground.Call(window) // or the menu would stay open
	picked, _, _ := trackMenu.Call(m, 0x100|0x80|0x20, uintptr(at.x), uintptr(at.y), 0, window, 0)
	return picked
}
