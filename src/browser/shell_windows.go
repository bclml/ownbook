package browser

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

//go:embed bar.html
var barPage string

//go:embed new.html
var newPage string

// shell is YourBook's own browser: a window with a bar, and a view for each tab.
// The first tab is YourBook and can't be closed.
//
// Everything in it happens on one thread, as Windows wants. Others use do.
type shell struct {
	w      *Window
	window uintptr
	engine *object
	bar    *view
	tabs   []*view
	active *view
	closed []string // addresses, to open them again
	home   string   // the address of YourBook itself
	place  string   // the file that remembers where the window was
	height int32    // of the bar, which tells it itself
	full   bool     // a video fills the screen
	style  uintptr  // before that
	before placement
	number int
	ready  func(error)

	mu   sync.Mutex
	work []func()
	gone bool
}

func own() bool { return enginePath() != "" }

// openOwn starts the browser on a thread of its own.
func openOwn(dir, address string, sink Sink) (*Window, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	dir = filepath.Join(dir, "own")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	w := newWindow(sink, u.Host)
	s := &shell{w: w, height: 84, home: address, place: filepath.Join(dir, "window.json")}
	w.own = s
	result := make(chan error, 1)
	s.ready = func(err error) {
		select {
		case result <- err:
		default:
		}
	}
	go s.run(dir)
	if err := <-result; err != nil {
		return nil, err
	}
	go w.follow()
	return w, nil
}

func (s *shell) run(dir string) {
	runtime.LockOSThread() // and it ends with the window
	defer close(s.w.done)
	threadDPI.Call(^uintptr(3)) // sharp on every screen; missing before Windows 10
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
		s.ready(err)
		return
	}
	defer windows.CoUninitialize()
	title, _ := windows.UTF16PtrFromString("YourBook") // it holds no zero
	s.window, _, _ = createWindow.Call(0, uintptr(unsafe.Pointer(register())), uintptr(unsafe.Pointer(title)), overlapped|clipping, useDefault, useDefault, 1280, 860, 0, 0, 0, 0)
	if s.window == 0 {
		s.ready(errors.New("Windows didn't make a window"))
		return
	}
	shells.Store(s.window, s)
	defer shells.Delete(s.window)
	dark(s.window)
	s.restorePlace()
	fail := func(err error) {
		s.ready(err)
		destroyWindow.Call(s.window)
	}
	if err := startEngine(dir, func(engine *object, err error) {
		if err != nil {
			fail(err)
			return
		}
		s.engine = engine
		s.openBar(fail)
	}); err != nil {
		fail(err)
	}
	var m windowMessage
	for {
		if more, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(more) <= 0 {
			break
		}
		translateMessage.Call(uintptr(unsafe.Pointer(&m)))
		dispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
	s.ready(errors.New("the window was closed"))
}

// do runs something on the window's thread.
func (s *shell) do(f func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gone {
		return false
	}
	s.work = append(s.work, f)
	postMessage.Call(s.window, wmWork, 0, 0)
	return true
}

func (s *shell) message(message uint32, w, l uintptr) (answer uintptr, done bool) {
	switch message {
	case wmWork:
		s.mu.Lock()
		work := s.work
		s.work = nil
		s.mu.Unlock()
		for _, f := range work {
			f()
		}
		return 0, true
	case wmSize:
		s.layout()
	case wmMove:
		for _, v := range s.views() {
			_ = v.control.call(notifyMoved) // menus would open in the old place
		}
	case wmFocus:
		if s.active != nil {
			_ = s.active.control.call(moveFocus, 0)
		}
		return 0, true
	case wmSettings:
		dark(s.window)
	case wmDPI:
		r := (*rect)(asPointer(l)) // Windows suggests where
		setPos.Call(s.window, 0, uintptr(r.left), uintptr(r.top), uintptr(r.right-r.left), uintptr(r.bottom-r.top), 0x14)
		return 0, true
	case wmClose:
		s.savePlace()
		destroyWindow.Call(s.window)
		return 0, true
	case wmDestroy:
		s.mu.Lock()
		s.gone = true
		s.mu.Unlock()
		for _, v := range s.views() {
			v.end()
		}
		s.tabs, s.bar, s.active = nil, nil, nil
		if s.engine != nil {
			s.engine.release()
			s.engine = nil
		}
		postQuit.Call(0)
		return 0, true
	}
	return 0, false
}

func (s *shell) views() []*view {
	if s.bar == nil {
		return s.tabs
	}
	return append([]*view{s.bar}, s.tabs...)
}

// layout gives every view its place, and sleeps those nobody sees.
func (s *shell) layout() {
	if s.bar == nil {
		return
	}
	var r rect
	clientRect.Call(s.window, uintptr(unsafe.Pointer(&r)))
	top := s.height
	if s.full {
		top = 0
	}
	small, _, _ := isIconic.Call(s.window)
	_ = s.bar.control.place(rect{0, 0, r.right, top})
	s.bar.show(!s.full && small == 0)
	for _, v := range s.tabs {
		if v == s.active && small == 0 {
			_ = v.control.place(rect{0, top, r.right, max(top, r.bottom)})
		}
		v.show(v == s.active && small == 0)
	}
}

type barTab struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Own     bool   `json:"own"`
	Busy    bool   `json:"busy"`
	Back    bool   `json:"back"`
	Forward bool   `json:"forward"`
	Saved   bool   `json:"saved"`
}

// draw tells the bar what there is.
func (s *shell) draw() {
	if s.bar == nil || s.active == nil {
		return
	}
	state := struct {
		Tabs   []barTab `json:"tabs"`
		Active string   `json:"active"`
	}{Active: s.active.id}
	for _, v := range s.tabs {
		state.Tabs = append(state.Tabs, v.barTab())
	}
	s.bar.tell(state)
	title := "YourBook"
	if s.active != s.tabs[0] {
		title = s.active.barTab().Title + " - YourBook"
	}
	if p, err := windows.UTF16PtrFromString(title); err == nil {
		setText.Call(s.window, uintptr(unsafe.Pointer(p)))
	}
}

func (s *shell) show(v *view) {
	if v == nil || v == s.active {
		return
	}
	s.active = v
	s.layout()
	s.draw()
	_ = v.control.call(moveFocus, 0)
}

func (s *shell) tab(id string) *view {
	for _, v := range s.tabs {
		if v.id == id {
			return v
		}
	}
	return nil
}

func (s *shell) close(v *view) {
	at := slices.Index(s.tabs, v)
	if at <= 0 {
		return // YourBook stays
	}
	if v.url != "" {
		s.closed = append(s.closed, v.url)
		s.closed = s.closed[max(0, len(s.closed)-20):]
	}
	if v == s.active {
		next := at + 1
		if next == len(s.tabs) {
			next = at - 1
		}
		s.show(s.tabs[next])
	}
	s.tabs = slices.Delete(s.tabs, at, at+1)
	s.emit(v.id, "Target.detachedFromTarget", map[string]any{"sessionId": v.id})
	v.end()
	s.draw()
}

// newTab opens a tab in front. An empty address is an empty tab.
func (s *shell) newTab(address string) {
	s.number++
	s.open("tab"+strconv.Itoa(s.number), func(v *view, err error) {
		if err != nil {
			return // the window is closing
		}
		s.addTab(v) // first, so that nothing of its first page is missed
		if address == "" {
			_ = v.page.say(navigateText, newPage)
		} else {
			_ = v.page.say(navigate, address)
		}
		if address == "" {
			s.typeAddress()
		}
	})
}

func (s *shell) addTab(v *view) {
	s.tabs = append(s.tabs, v)
	s.show(v)
	if !v.own() { // what is read in YourBook itself isn't followed
		v.ask("Page.enable", "{}", func(string, error) {})
		s.emit(v.id, "Target.attachedToTarget", map[string]any{"sessionId": v.id, "targetInfo": target{TargetID: v.id, Type: "page", URL: v.url}})
	}
}

// typeAddress puts the cursor in the address bar.
func (s *shell) typeAddress() {
	_ = s.bar.control.call(moveFocus, 0)
	s.bar.tell(map[string]bool{"type": true})
}

// front shows the window, over others if Windows allows it.
func (s *shell) front() {
	if hideWindow { // far from every screen, as pages in a hidden one sleep
		setPos.Call(s.window, 0, away, away, 0, 0, 0x55)
		return
	}
	if small, _, _ := isIconic.Call(s.window); small != 0 {
		showWindow.Call(s.window, swRestore)
	}
	showWindow.Call(s.window, swShow)
	setForeground.Call(s.window)
}

func (s *shell) savePlace() {
	if s.full {
		return
	}
	p := placement{}
	p.Size = uint32(unsafe.Sizeof(p))
	if ok, _, _ := getPlacement.Call(s.window, uintptr(unsafe.Pointer(&p))); ok == 0 {
		return
	}
	if data, err := json.Marshal(p); err == nil {
		_ = os.WriteFile(s.place, data, 0o600) // only the size is lost
	}
}

func (s *shell) restorePlace() {
	var p placement
	data, err := os.ReadFile(s.place)
	if err != nil || hideWindow || json.Unmarshal(data, &p) != nil || p.Normal[2]-p.Normal[0] < 300 || p.Normal[3]-p.Normal[1] < 200 {
		return
	}
	if p.Size = uint32(unsafe.Sizeof(p)); p.Show != swBiggest {
		p.Show = 1
	}
	setPlacement.Call(s.window, uintptr(unsafe.Pointer(&p))) // moves it back if that screen is gone
}

// fill lets a video fill the screen, or ends that.
func (s *shell) fill(on bool) {
	if on == s.full {
		return
	}
	const style = ^uintptr(15) // -16
	s.full = on
	if on {
		s.style, _, _ = getStyle.Call(s.window, style)
		s.before.Size = uint32(unsafe.Sizeof(s.before))
		getPlacement.Call(s.window, uintptr(unsafe.Pointer(&s.before)))
		setStyle.Call(s.window, style, s.style&^overlapped)
		showWindow.Call(s.window, swRestore) // a big one would stop at the taskbar
		showWindow.Call(s.window, swBiggest)
	} else {
		setStyle.Call(s.window, style, s.style)
		showWindow.Call(s.window, swRestore)
		setPlacement.Call(s.window, uintptr(unsafe.Pointer(&s.before)))
		setPos.Call(s.window, 0, 0, 0, 0, 0, 0x27) // draws the frame again
	}
	s.layout()
}

func (s *shell) emit(session, method string, params any) {
	if data, err := json.Marshal(params); err == nil {
		s.w.event(message{Method: method, SessionID: session, Params: data})
	}
}

// ask answers what Window asks of a browser: some of it itself, the rest by the
// tab it is about.
func (s *shell) ask(ctx context.Context, session, method string, params any) (json.RawMessage, error) {
	type reply struct {
		data json.RawMessage
		err  error
	}
	c := make(chan reply, 1)
	data, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	if params == nil {
		data = []byte("{}")
	}
	ok := s.do(func() {
		if session != "" {
			v := s.tab(session)
			if v == nil {
				c <- reply{err: errors.New("the tab was closed")}
				return
			}
			v.ask(method, string(data), func(data string, err error) { c <- reply{json.RawMessage(data), err} })
			return
		}
		switch method {
		case "Target.createTarget":
			p, _ := params.(map[string]any)
			if address, _ := p["url"].(string); address == s.home {
				s.show(s.tabs[0])
			} else {
				s.newTab(address)
			}
			s.front()
		case "Browser.close":
			s.savePlace()
			destroyWindow.Call(s.window)
		}
		c <- reply{data: json.RawMessage("{}")}
	})
	if !ok {
		return nil, errors.New("the browser was closed")
	}
	select {
	case r := <-c:
		return r.data, r.err
	case <-s.w.done:
		return nil, errors.New("the browser was closed")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func lightApps() (light, ok bool) {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false, false
	}
	defer k.Close()
	n, _, err := k.GetIntegerValue("AppsUseLightTheme")
	return n != 0, err == nil
}
