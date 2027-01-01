package meshcore

import (
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	portClass = windows.GUID{Data1: 0x4D36E978, Data2: 0xE325, Data3: 0x11CE, Data4: [8]byte{0xBF, 0xC1, 0x08, 0x00, 0x2B, 0xE1, 0x03, 0x18}}
	portName  = regexp.MustCompile(`\((COM\d{1,3})\)`)
	portID    = regexp.MustCompile(`^COM\d{1,3}$`)
)

// Ports lists what is plugged in. It only reads Windows' own list: opening a
// device to look at it could disturb whatever it is doing.
func Ports() []Port {
	out := []Port{}
	set, err := windows.SetupDiGetClassDevsEx(&portClass, "", 0, windows.DIGCF_PRESENT, 0, "")
	if err != nil {
		return out
	}
	defer set.Close()
	for i := 0; ; i++ {
		device, err := set.EnumDeviceInfo(i)
		if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) || i > 200 {
			return out
		}
		if err != nil {
			continue
		}
		where, _ := set.DeviceRegistryProperty(device, windows.SPDRP_ENUMERATOR_NAME)
		if w, _ := where.(string); w != "USB" && w != "FTDIBUS" { // not Bluetooth or a built-in port
			continue
		}
		v, _ := set.DeviceRegistryProperty(device, windows.SPDRP_FRIENDLYNAME)
		name, _ := v.(string)
		if m := portName.FindStringSubmatch(name); m != nil {
			out = append(out, Port{ID: m[1], Name: strings.TrimSpace(strings.Replace(name, m[0], "", 1)) + ", " + m[1]})
		}
	}
}

type serialPort struct {
	h      windows.Handle
	closed atomic.Bool
}

func openSerial(port string) (io.ReadWriteCloser, error) {
	if !portID.MatchString(port) {
		return nil, errors.New("not a USB port")
	}
	name, err := windows.UTF16PtrFromString(`\\.\` + port)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, err
	}
	// 115200 bits a second, 8 bits, and both lines that say "a computer is
	// here". Some boards say nothing without the first, and some start over if
	// they see only one of them.
	const binary, dtrOn, rtsOn = 1, 1 << 4, 1 << 12
	var d windows.DCB
	d.DCBlength = uint32(unsafe.Sizeof(d))
	err = windows.GetCommState(h, &d)
	if err == nil {
		d.BaudRate, d.ByteSize, d.Parity, d.StopBits, d.Flags = 115200, 8, 0, 0, binary|dtrOn|rtsOn
		err = windows.SetCommState(h, &d)
	}
	if err == nil { // a read takes what is there, or waits a moment for the first byte
		const now = 0xFFFFFFFF
		err = windows.SetCommTimeouts(h, &windows.CommTimeouts{ReadIntervalTimeout: now, ReadTotalTimeoutMultiplier: now, ReadTotalTimeoutConstant: 40, WriteTotalTimeoutConstant: 3000})
	}
	if err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	return &serialPort{h: h}, nil
}

func (s *serialPort) Read(p []byte) (int, error) {
	for !s.closed.Load() {
		var n uint32
		if err := windows.ReadFile(s.h, p, &n, nil); err != nil {
			return 0, err
		}
		if n > 0 {
			return int(n), nil
		}
	}
	return 0, io.EOF
}

func (s *serialPort) Write(p []byte) (int, error) {
	if s.closed.Load() {
		return 0, os.ErrClosed
	}
	var n uint32
	err := windows.WriteFile(s.h, p, &n, nil)
	if err == nil && int(n) < len(p) {
		err = io.ErrShortWrite
	}
	return int(n), err
}

func (s *serialPort) Close() error {
	if s.closed.Swap(true) {
		return nil
	}
	return windows.CloseHandle(s.h)
}
