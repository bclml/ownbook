package browser

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The web engine of Windows (WebView2) is used through COM: an object starts
// with a pointer to a table of functions, and a function is known by its place
// in that table. The places are those of Microsoft's WebView2.h and never change.

// object is someone else's COM object.
type object struct{ table *[128]uintptr }

const (
	noInterface = 0x80004002
	pointer     = 0x80004003
)

func asPointer(p uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&p)) }

func asObject(p uintptr) *object { return (*object)(asPointer(p)) }

// call runs the function at a place in the table.
//
//go:uintptrescapes
func (o *object) call(place int, args ...uintptr) error {
	code, _, _ := syscall.SyscallN(o.table[place], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	if int32(code) < 0 {
		return fmt.Errorf("the web engine of Windows refused (%d, %#x)", place, uint32(code))
	}
	return nil
}

func (o *object) hold()    { _ = o.call(1) }
func (o *object) release() { _, _, _ = syscall.SyscallN(o.table[2], uintptr(unsafe.Pointer(o))) }

// get asks for another object.
func (o *object) get(place int) (*object, error) {
	var found *object
	if err := o.call(place, uintptr(unsafe.Pointer(&found))); err != nil {
		return nil, err
	}
	if found == nil {
		return nil, fmt.Errorf("the web engine of Windows gave nothing (%d)", place)
	}
	return found, nil
}

// as asks for a newer set of functions. Old engines don't have all of them.
func (o *object) as(id string) *object {
	guid, err := windows.GUIDFromString(id)
	if err != nil {
		return nil
	}
	var found *object
	if o.call(0, uintptr(unsafe.Pointer(&guid)), uintptr(unsafe.Pointer(&found))) != nil {
		return nil
	}
	return found
}

func (o *object) number(place int) int32 {
	var n int32
	_ = o.call(place, uintptr(unsafe.Pointer(&n))) // it stays 0
	return n
}

func (o *object) text(place int) string {
	var p *uint16
	if o.call(place, uintptr(unsafe.Pointer(&p))) != nil || p == nil {
		return ""
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(p))
	return windows.UTF16PtrToString(p)
}

// say calls a function that takes only text.
func (o *object) say(place int, text string) error {
	p, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return err
	}
	return o.call(place, uintptr(unsafe.Pointer(p)))
}

// on asks for an event.
func (o *object) on(place int, do func(from, about uintptr)) error {
	var token int64
	h := handler(func(from, about uintptr) { do(from, about) })
	defer h.drop()
	return o.call(place, uintptr(unsafe.Pointer(h)), uintptr(unsafe.Pointer(&token)))
}

// What the engine asks our objects if they are. It only makes sure of the one
// that waits for its start.
var (
	unknown       = windows.GUID{Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	engineStarted = windows.GUID{Data1: 0x4E8A3389, Data2: 0xC9D8, Data3: 0x4BD2, Data4: [8]byte{0xB6, 0xB5, 0x12, 0x4F, 0xEE, 0x6C, 0xC1, 0x4D}}
)

// ours is an object of our own, which the engine calls back. All the callbacks
// that are used here have two arguments.
type ours struct {
	table *[4]uintptr
	refs  int32
	do    func(a, b uintptr)
}

var (
	oursMu  sync.Mutex
	alive   = map[*ours]bool{} // keeps them from being cleaned up by Go
	methods = sync.OnceValue(func() *[4]uintptr {
		return &[4]uintptr{
			windows.NewCallback(func(o *ours, id *windows.GUID, out **ours) uintptr {
				if out == nil {
					return pointer
				}
				if *id != unknown && *id != engineStarted {
					*out = nil
					return noInterface
				}
				o.count(1)
				*out = o
				return 0
			}),
			windows.NewCallback(func(o *ours) uintptr { return o.count(1) }),
			windows.NewCallback(func(o *ours) uintptr { return o.count(-1) }),
			windows.NewCallback(func(o *ours, a, b uintptr) uintptr { o.do(a, b); return 0 }),
		}
	})
)

func handler(do func(a, b uintptr)) *ours {
	o := &ours{table: methods(), refs: 1, do: do}
	oursMu.Lock()
	defer oursMu.Unlock()
	alive[o] = true
	return o
}

func (o *ours) count(by int32) uintptr {
	oursMu.Lock()
	defer oursMu.Unlock()
	o.refs += by
	if o.refs <= 0 {
		delete(alive, o)
	}
	return uintptr(o.refs)
}

func (o *ours) drop() { o.count(-1) }

type rect struct{ left, top, right, bottom int32 }

// place puts a view somewhere in the window. The four numbers go over in the
// way that each kind of processor hands over a small structure.
func (o *object) place(r rect) error {
	const putBounds = 6
	switch runtime.GOARCH {
	case "amd64":
		return o.call(putBounds, uintptr(unsafe.Pointer(&r)))
	case "arm64":
		two := *(*[2]uint64)(unsafe.Pointer(&r))
		return o.call(putBounds, uintptr(two[0]), uintptr(two[1]))
	}
	return o.call(putBounds, uintptr(r.left), uintptr(r.top), uintptr(r.right), uintptr(r.bottom))
}
