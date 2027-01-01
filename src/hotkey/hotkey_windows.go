package hotkey

import (
	"syscall"

	"golang.org/x/sys/windows"
)

var (
	keyState = windows.NewLazySystemDLL("user32.dll").NewProc("GetAsyncKeyState")
	codes    = map[string]uintptr{
		"Mouse4": 0x05, "Mouse5": 0x06, "CapsLock": 0x14, "ControlLeft": 0xA2, "ControlRight": 0xA3, "AltLeft": 0xA4,
		"ShiftLeft": 0xA0, "Backquote": 0xC0, "KeyV": 'V', "KeyT": 'T', "F8": 0x77, "F9": 0x78,
	}
)

// Works reports whether this system can tell.
func Works() bool { return keyState.Find() == nil }

// Held reports whether a key is down now.
func Held(key string) bool {
	code, ok := codes[key]
	if !ok || !Works() {
		return false
	}
	state, _, _ := syscall.SyscallN(keyState.Addr(), code)
	return state&0x8000 != 0
}
