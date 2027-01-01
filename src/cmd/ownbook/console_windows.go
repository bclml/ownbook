package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel = windows.NewLazySystemDLL("kernel32.dll")
	user   = windows.NewLazySystemDLL("user32.dll")
)

// hideConsole does away with the black window that Windows gives a program that
// was opened with a double click. Programs that Ownbook starts, such as Tor,
// need a console, or each would open a window of its own. So there is one that
// nobody sees.
//
// Someone who typed a command sees its answers as ever.
func hideConsole() (hidden bool) {
	var list [2]uint32
	n, _, _ := kernel.NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&list[0])), 2)
	if n > 1 {
		return false // a command line is there too
	}
	if n == 0 { // the manifest asked for none, which Windows knows since late 2024
		quiet := struct {
			mode, use int32
			show      uint16
		}{mode: 2}
		if p := kernel.NewProc("AllocConsoleWithOptions"); p.Find() == nil {
			p.Call(uintptr(unsafe.Pointer(&quiet)), 0)
			return true
		}
		kernel.NewProc("AllocConsole").Call()
	}
	if window, _, _ := kernel.NewProc("GetConsoleWindow").Call(); window != 0 {
		user.NewProc("ShowWindow").Call(window, 0)
	}
	return true
}

// showProblem is for someone who has no console to read it in.
func showProblem(text string) {
	t, err := windows.UTF16PtrFromString(text)
	title, _ := windows.UTF16PtrFromString("Ownbook") // it holds no zero
	if err == nil {
		_, _ = windows.MessageBox(0, t, title, windows.MB_ICONWARNING|windows.MB_SETFOREGROUND)
	}
}

// letOthersInFront allows the Ownbook that runs already to show its window.
func letOthersInFront() { user.NewProc("AllowSetForegroundWindow").Call(uintptr(^uint32(0))) }
