package awake

import (
	"context"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const can = true

var (
	kernel = windows.NewLazySystemDLL("kernel32.dll")
	state  = kernel.NewProc("SetThreadExecutionState")
	power  = kernel.NewProc("GetSystemPowerStatus")
)

const (
	continuous     = 0x80000000
	systemRequired = 0x00000001
)

// onBattery asks Windows. Unknown counts as plugged in.
func onBattery() bool {
	var s struct {
		AC, Flag, Percent, Saver byte
		Left, Full               uint32
	}
	ok, _, _ := power.Call(uintptr(unsafe.Pointer(&s)))
	return ok != 0 && s.AC == 0
}

func hold(ctx context.Context) {
	runtime.LockOSThread() // Windows remembers this per thread
	defer runtime.UnlockOSThread()
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		flags := uintptr(continuous | systemRequired)
		if onBattery() {
			flags = continuous
		}
		state.Call(flags)
		select {
		case <-ctx.Done():
			state.Call(continuous)
			return
		case <-tick.C:
		}
	}
}
