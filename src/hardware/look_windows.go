package hardware

import (
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	kernel      = windows.NewLazySystemDLL("kernel32.dll")
	memoryState = kernel.NewProc("GlobalMemoryStatusEx")
	powerState  = kernel.NewProc("GetSystemPowerStatus")
)

func look(c *Computer) {
	c.CPU = value(`HARDWARE\DESCRIPTION\System\CentralProcessor\0`, "ProcessorNameString")
	var m struct {
		size, load                                           uint32
		total, free, totalPage, freePage, totalV, freeV, ext uint64
	}
	m.size = uint32(unsafe.Sizeof(m))
	if ok, _, _ := memoryState.Call(uintptr(unsafe.Pointer(&m))); ok != 0 {
		c.Memory = int64(m.total)
	}
	names := []string{}
	for n := range 8 {
		name := value(fmt.Sprintf(`SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}\%04d`, n), "DriverDesc")
		if name != "" && !strings.Contains(name, "Basic") {
			names = append(names, name)
		}
	}
	c.Graphics = strings.Join(names, ", ")
}

func value(path, name string) string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	text, _, _ := k.GetStringValue(name)
	return text
}

func lookPower(c *Computer) {
	var p struct {
		line, flag, percent, saver byte
		left, full                 uint32
	}
	if ok, _, _ := powerState.Call(uintptr(unsafe.Pointer(&p))); ok == 0 {
		return
	}
	c.Battery = p.flag != 128 && p.flag != 255 // 128: none, 255: unknown
	c.OnPower = !c.Battery || p.line != 0
}
