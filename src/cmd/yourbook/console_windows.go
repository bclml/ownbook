package main

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel = windows.NewLazySystemDLL("kernel32.dll")
	user   = windows.NewLazySystemDLL("user32.dll")
)

// hideConsole does away with the black window that Windows gives a program that
// was opened with a double click. Programs that YourBook starts, such as Tor,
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
	title, _ := windows.UTF16PtrFromString("YourBook") // it holds no zero
	if err == nil {
		_, _ = windows.MessageBox(0, t, title, windows.MB_ICONWARNING|windows.MB_SETFOREGROUND)
	}
}

// letOthersInFront allows the YourBook that runs already to show its window.
func letOthersInFront() { user.NewProc("AllowSetForegroundWindow").Call(uintptr(^uint32(0))) }

func askYes(question string) bool {
	t, err := windows.UTF16PtrFromString(question)
	title, _ := windows.UTF16PtrFromString("YourBook") // it holds no zero
	if err != nil {
		return false
	}
	answer, _ := windows.MessageBox(0, t, title, windows.MB_YESNO|windows.MB_ICONQUESTION|windows.MB_SETFOREGROUND)
	return answer == 6
}

// closeOther ends the YourBook that has its page at an address, if one runs. It
// touches no other program. YourBook's files survive that, as they survive a
// power cut.
func closeOther(address string) error {
	at, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	size := uint32(1 << 16)
	table := make([]byte, size)
	get := windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")
	code := uintptr(windows.ERROR_INSUFFICIENT_BUFFER)
	for tries := 0; tries < 5 && code == uintptr(windows.ERROR_INSUFFICIENT_BUFFER); tries++ {
		table = make([]byte, size)
		code, _, _ = get.Call(uintptr(unsafe.Pointer(&table[0])), uintptr(unsafe.Pointer(&size)), 0, windows.AF_INET, 3, 0) // those that listen
	}
	if code != 0 {
		return errors.New("Windows didn't say which program is the older YourBook")
	}
	const row = 24
	for i := range int(binary.LittleEndian.Uint32(table)) {
		r := table[4+i*row:][:row]
		if binary.BigEndian.Uint16(r[8:]) != at.Port() || netip.AddrFrom4([4]byte(r[4:8])) != at.Addr() {
			continue
		}
		return end(binary.LittleEndian.Uint32(r[20:]))
	}
	return nil
}

func end(id uint32) error {
	p, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, id)
	if err != nil {
		return errors.New("the older YourBook can't be closed from here. Close it yourself first")
	}
	defer windows.CloseHandle(p)
	path := make([]uint16, 1024)
	n := uint32(len(path))
	if err := windows.QueryFullProcessImageName(p, 0, &path[0], &n); err != nil {
		return err
	}
	program := strings.ToLower(filepath.Base(windows.UTF16ToString(path[:n])))
	if !strings.Contains(program, "yourbook") && !strings.Contains(program, "ownbook") { // its name until 0.1.6
		return errors.New("another program uses YourBook's place on this computer: " + windows.UTF16ToString(path[:n]))
	}
	if err := windows.TerminateProcess(p, 0); err != nil {
		return err
	}
	_, err = windows.WaitForSingleObject(p, 10000)
	return err
}
