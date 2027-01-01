package browser

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/bclml/yourbook/src/icon"
)

var (
	user = windows.NewLazySystemDLL("user32.dll")
	dwm  = windows.NewLazySystemDLL("dwmapi.dll")

	registerClass    = user.NewProc("RegisterClassExW")
	createWindow     = user.NewProc("CreateWindowExW")
	destroyWindow    = user.NewProc("DestroyWindow")
	defaultProc      = user.NewProc("DefWindowProcW")
	getMessage       = user.NewProc("GetMessageW")
	translateMessage = user.NewProc("TranslateMessage")
	dispatchMessage  = user.NewProc("DispatchMessageW")
	postMessage      = user.NewProc("PostMessageW")
	postQuit         = user.NewProc("PostQuitMessage")
	showWindow       = user.NewProc("ShowWindow")
	setForeground    = user.NewProc("SetForegroundWindow")
	isIconic         = user.NewProc("IsIconic")
	clientRect       = user.NewProc("GetClientRect")
	setText          = user.NewProc("SetWindowTextW")
	setPos           = user.NewProc("SetWindowPos")
	threadDPI        = user.NewProc("SetThreadDpiAwarenessContext")
	getPlacement     = user.NewProc("GetWindowPlacement")
	setPlacement     = user.NewProc("SetWindowPlacement")
	getStyle         = user.NewProc("GetWindowLongW")
	setStyle         = user.NewProc("SetWindowLongW")
	keyState         = user.NewProc("GetKeyState")
	makeIcon         = user.NewProc("CreateIconFromResourceEx")
	loadCursor       = user.NewProc("LoadCursorW")
	setAttribute     = dwm.NewProc("DwmSetWindowAttribute")
)

const (
	wmDestroy, wmMove, wmSize, wmFocus, wmClose = 0x02, 0x03, 0x05, 0x07, 0x10
	wmSettings, wmDPI, wmWork                   = 0x1A, 0x2E0, 0x8001

	overlapped = 0x00CF0000
	clipping   = 0x02000000 // the views draw themselves
	useDefault = 0x80000000
	swBiggest  = 3
	swShow     = 5
	swRestore  = 9
	away       = ^uintptr(9999) // -10000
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

type windowMessage struct {
	window         uintptr
	message        uint32
	wParam, lParam uintptr
	time           uint32
	x, y           int32
	private        uint32
}

type placement struct {
	Size, Flags, Show      uint32
	MinX, MinY, MaxX, MaxY int32
	Normal                 [4]int32
}

func iconOf(size int) uintptr {
	data := icon.PNG(size)
	h, _, _ := makeIcon.Call(uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 1, 0x30000, uintptr(size), uintptr(size), 0)
	if h == 0 { // Windows 8 and older take no PNG
		data = bitmap(data)
		h, _, _ = makeIcon.Call(uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 1, 0x30000, uintptr(size), uintptr(size), 0)
	}
	return h
}

// bitmap is the older form of an icon: the lowest line first, then a mask.
func bitmap(data []byte) []byte {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return data
	}
	n := img.Bounds().Dx()
	var out bytes.Buffer
	_ = binary.Write(&out, binary.LittleEndian, []uint32{40, uint32(n), uint32(2 * n), 1 | 32<<16, 0, uint32(4 * n * n), 0, 0, 0, 0})
	for y := n - 1; y >= 0; y-- {
		for x := range n {
			r, g, b, a := img.At(x, y).RGBA()
			out.Write([]byte{byte(b >> 8), byte(g >> 8), byte(r >> 8), byte(a >> 8)})
		}
	}
	out.Write(make([]byte, (n+31)/32*4*n))
	return out.Bytes()
}

var (
	shells   sync.Map // window to *shell
	register = sync.OnceValue(func() *uint16 {
		name, _ := windows.UTF16PtrFromString("YourBookBrowser") // it holds no zero
		var self windows.Handle
		_ = windows.GetModuleHandleEx(0, nil, &self) // ourselves, always there
		cursor, _, _ := loadCursor.Call(0, 32512)
		c := windowClass{instance: self, icon: iconOf(32), small: iconOf(16), cursor: cursor, name: name,
			proc: windows.NewCallback(func(window uintptr, message uint32, w, l uintptr) uintptr {
				if s, ok := shells.Load(window); ok {
					if answer, done := s.(*shell).message(message, w, l); done {
						return answer
					}
				}
				r, _, _ := defaultProc.Call(window, uintptr(message), w, l)
				return r
			})}
		c.size = uint32(unsafe.Sizeof(c))
		registerClass.Call(uintptr(unsafe.Pointer(&c)))
		return name
	})
)

// dark makes the title bar dark when the person's apps are.
func dark(window uintptr) {
	on := uint32(0)
	if light, ok := lightApps(); ok && !light {
		on = 1
	}
	setAttribute.Call(window, 20, uintptr(unsafe.Pointer(&on)), 4)
}
