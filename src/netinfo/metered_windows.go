package netinfo

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var hintCall = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetNetworkConnectivityHint")

func metered() bool {
	if hintCall.Find() != nil { // before Windows 10 version 2004
		return false
	}
	var hint struct {
		level, cost              int32
		nearLimit, over, roaming byte
	}
	failed, _, _ := hintCall.Call(uintptr(unsafe.Pointer(&hint)))
	const fixed, variable = 2, 3
	return failed == 0 && (hint.cost == fixed || hint.cost == variable || hint.roaming != 0)
}
