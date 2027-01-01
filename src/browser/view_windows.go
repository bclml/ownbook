package browser

import (
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Places in the tables of the engine; see com_windows.go.
const (
	// the engine
	createView = 3
	// what holds a view in the window
	setVisible, moveFocus, onKey, notifyMoved, closeView, getPage = 4, 12, 19, 23, 24, 25
	// the page in it
	getSettings, navigate, navigateText, onStarting, onSource, onHistory, onCompleted = 3, 5, 6, 7, 11, 13, 15
	onFailed, reload, tellPage, onTold, askProtocol                                   = 25, 31, 32, 34, 36
	canGoBack, canGoForward, goBack, goForward, listenTo                              = 38, 39, 40, 41, 42
	onNewWindow, onTitle, getTitle, onFull, isFull, onWindowClose                     = 44, 46, 48, 52, 54, 59
	onDownload                                                                        = 75
	// how a page behaves
	statusBar, devTools, menus, zoom, browserKeys, savePasswords = 10, 12, 14, 18, 24, 26
)

const (
	page4     = "{20D02D59-6DF2-42DC-BD06-F98A694B1302}" // since 2021
	settings4 = "{CB56846C-4168-4D53-B04F-03B6D6796FF2}"
)

// view is a web page in the window.
type view struct {
	s             *shell
	id            string
	control, page *object
	title, url    string
	busy, saved   bool
	visible       *bool // nil at first: then it is as its window was
}

// open makes a view. Done runs later, on the window's thread.
func (s *shell) open(id string, done func(*view, error)) {
	h := handler(func(code, control uintptr) {
		if int32(code) < 0 || control == 0 || s.engine == nil {
			done(nil, errors.New("the web engine of Windows made no page"))
			return
		}
		v := &view{s: s, id: id, control: asObject(control)}
		v.control.hold()
		page, err := v.control.get(getPage)
		if err != nil {
			v.control.release()
			done(nil, err)
			return
		}
		v.page = page
		v.listen()
		done(v, nil)
	})
	defer h.drop()
	if err := s.engine.call(createView, s.window, uintptr(unsafe.Pointer(h))); err != nil {
		done(nil, err)
	}
}

func (v *view) end() {
	if v.control == nil {
		return
	}
	_ = v.control.call(closeView)
	v.page.release()
	v.control.release()
	v.control, v.page = nil, nil
}

func flag(on bool) uintptr {
	if on {
		return 1
	}
	return 0
}

func (v *view) show(on bool) {
	if v.visible == nil || *v.visible != on {
		v.visible = &on
		_ = v.control.call(setVisible, flag(on))
	}
}

// tell sends the bar something.
func (v *view) tell(what any) {
	if data, err := json.Marshal(what); err == nil {
		_ = v.page.say(tellPage, string(data))
	}
}

func (v *view) own() bool { return v.id == "own" }

func (v *view) barTab() barTab {
	t := barTab{ID: v.id, Title: v.title, URL: v.url, Own: v.own(), Busy: v.busy, Saved: v.saved, Back: v.page.number(canGoBack) != 0, Forward: v.page.number(canGoForward) != 0}
	if t.Own {
		t.Title, t.URL = "YourBook", "" // its address is nobody's business
	} else if t.Title == "" {
		t.Title = "New tab"
	}
	return t
}

// openBar makes the bar, then YourBook's own tab, and shows the window.
func (s *shell) openBar(fail func(error)) {
	s.open("bar", func(bar *view, err error) {
		if err != nil {
			fail(err)
			return
		}
		s.bar = bar
		if set, err := bar.page.get(getSettings); err == nil {
			for _, place := range []int{statusBar, devTools, menus, zoom} {
				_ = set.call(place, 0)
			}
			set.release()
		}
		_ = bar.page.on(onTold, func(_, about uintptr) { s.told(asObject(about).text(5)) })
		if err := bar.page.say(navigateText, barPage); err != nil {
			fail(err)
			return
		}
		s.open("own", func(v *view, err error) {
			if err == nil {
				err = v.page.say(navigate, s.home)
			}
			if err != nil {
				fail(err)
				return
			}
			s.addTab(v)
			s.front()
			s.ready(nil)
		})
	})
}

// told is what someone did in the bar.
func (s *shell) told(text string) {
	var m struct{ What, Tab, Text string }
	if json.Unmarshal([]byte(text), &m) != nil {
		return
	}
	if m.What == "ready" {
		s.draw()
		return
	}
	if m.What == "size" {
		if n, err := strconv.Atoi(m.Text); err == nil && n >= 84 && n <= 840 && int32(n) != s.height {
			s.height = int32(n)
			s.layout()
		}
		return
	}
	if m.What == "new" {
		s.newTab("")
		return
	}
	v := s.tab(m.Tab)
	if v == nil {
		return
	}
	switch m.What {
	case "show":
		s.show(v)
		_ = v.control.call(moveFocus, 0)
	case "close":
		s.close(v)
	case "back":
		_ = v.page.call(goBack)
	case "forward":
		_ = v.page.call(goForward)
	case "reload":
		_ = v.page.call(reload)
	case "go":
		if address := Address(m.Text); address != "" && v.own() {
			s.newTab(address) // YourBook stays where it is
		} else if address != "" {
			_ = v.page.say(navigate, address)
			_ = v.control.call(moveFocus, 0)
		}
	case "save":
		address := v.url
		if s.w.sink.Save == nil || v.saved {
			return
		}
		go func() {
			err := s.w.sink.Save(address)
			s.do(func() {
				if s.tab(v.id) != v {
					return
				}
				if err != nil {
					s.warn("This page can't be saved: " + err.Error() + ".")
				} else if v.url == address {
					v.saved = true
					s.draw()
				}
			})
		}()
	}
}

func (s *shell) warn(text string) {
	t, err := windows.UTF16PtrFromString(text)
	title, _ := windows.UTF16PtrFromString("YourBook")
	if err == nil {
		_, _ = windows.MessageBox(windows.HWND(s.window), t, title, windows.MB_ICONINFORMATION)
	}
}

// keys are the ones every browser has. The engine knows others itself, such as
// Ctrl+F, Ctrl+P, F5 and Alt+Left.
func (s *shell) key(code int32) bool {
	down := func(key uintptr) bool { r, _, _ := keyState.Call(key); return r&0x8000 != 0 }
	if code == 0x75 { // F6
		s.typeAddress()
		return true
	}
	if !down(0x11) || down(0x12) {
		return false
	}
	shift := down(0x10)
	switch {
	case code == 'T' && shift:
		if n := len(s.closed); n > 0 {
			address := s.closed[n-1]
			s.closed = s.closed[:n-1]
			s.newTab(address)
		}
	case code == 'T' || code == 'N' && !shift:
		s.newTab("")
	case (code == 'W' || code == 0x73) && !shift:
		s.close(s.active)
	case code == 'L' && !shift:
		s.typeAddress()
	case code == 0x09: // Tab
		step := 1
		if shift {
			step = len(s.tabs) - 1
		}
		for i, v := range s.tabs {
			if v == s.active {
				s.show(s.tabs[(i+step)%len(s.tabs)])
				break
			}
		}
	case code >= '1' && code <= '9' && !shift:
		if code == '9' {
			s.show(s.tabs[len(s.tabs)-1])
		} else if int(code-'1') < len(s.tabs) {
			s.show(s.tabs[code-'1'])
		}
	default:
		return false
	}
	return true
}

func (v *view) listen() {
	s := v.s
	_ = v.control.on(onKey, func(_, about uintptr) {
		about2 := asObject(about)
		if kind := about2.number(3); (kind == 0 || kind == 2) && len(s.tabs) > 0 {
			code := about2.number(4)
			if s.handles(code) {
				_ = about2.call(8, 1)
				s.do(func() { s.key(code) }) // not inside the engine's own call
			}
		}
	})
	if v.id == "bar" {
		return
	}
	if set, err := v.page.get(getSettings); err == nil {
		if newer := set.as(settings4); newer != nil {
			_ = newer.call(savePasswords, 1) // it asks each time
			newer.release()
		}
		set.release()
	}
	_ = v.page.on(onStarting, func(_, about uintptr) {
		a := asObject(about)
		address := a.text(3)
		if v.own() && !s.isHome(address) {
			_ = a.call(8, 1)
			s.do(func() { s.newTab(address) })
			return
		}
		v.busy = true
		s.draw()
	})
	_ = v.page.on(onCompleted, func(_, _ uintptr) { v.busy = false; s.draw() })
	_ = v.page.on(onSource, func(_, _ uintptr) {
		if v.url = v.page.text(4); v.url == "about:blank" {
			v.url = ""
		}
		v.saved = false
		s.draw()
	})
	_ = v.page.on(onHistory, func(_, _ uintptr) { s.draw() })
	_ = v.page.on(onTitle, func(_, _ uintptr) { v.title = v.page.text(getTitle); s.draw() })
	_ = v.page.on(onFull, func(_, _ uintptr) {
		s.do(func() {
			if v == s.active {
				s.fill(v.page.number(isFull) != 0)
			}
		})
	})
	_ = v.page.on(onWindowClose, func(_, _ uintptr) { s.do(func() { s.close(v) }) })
	_ = v.page.on(onFailed, func(_, about uintptr) {
		kind := asObject(about).number(3)
		s.do(func() {
			if kind == 0 { // all of it crashed
				destroyWindow.Call(s.window)
			} else if kind == 1 && v.page != nil {
				_ = v.page.call(reload)
			}
		})
	})
	_ = v.page.on(onNewWindow, func(_, about uintptr) { v.wants(asObject(about)) })
	if newer := v.page.as(page4); newer != nil {
		_ = newer.on(onDownload, func(_, about uintptr) { s.downloads(asObject(about)) })
		newer.release()
	}
	for _, name := range []string{"Network.responseReceived", "Page.frameNavigated", "Page.navigatedWithinDocument"} {
		if v.own() {
			break
		}
		p, err := windows.UTF16PtrFromString(name)
		if err != nil {
			continue
		}
		var from *object
		if v.page.call(listenTo, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&from))) == nil && from != nil {
			_ = from.on(3, func(_, about uintptr) {
				s.w.event(message{Method: name, SessionID: v.id, Params: json.RawMessage(asObject(about).text(3))})
			})
		}
	}
}

// handles reports whether a key is one of ours, without doing anything yet.
func (s *shell) handles(code int32) bool {
	down := func(key uintptr) bool { r, _, _ := keyState.Call(key); return r&0x8000 != 0 }
	if code == 0x75 {
		return true
	}
	if !down(0x11) || down(0x12) {
		return false
	}
	return strings.ContainsRune("TNWL123456789\x09\x73", code)
}

func (s *shell) isHome(address string) bool {
	u, err := url.Parse(address)
	return err == nil && (address == s.home || u.Scheme == "http" && u.Host == s.w.home)
}

// wants is a page that opens another window. That becomes a tab. The two stay
// connected, as signing in with another site needs it.
func (v *view) wants(about *object) {
	s := v.s
	if about.number(8) == 0 { // nobody clicked: an advertisement
		_ = about.call(6, 1)
		return
	}
	later, err := about.get(9)
	if err != nil {
		return
	}
	about.hold()
	s.number++
	s.open("tab"+strconv.Itoa(s.number), func(tab *view, err error) {
		if err == nil {
			_ = about.call(4, uintptr(unsafe.Pointer(tab.page)))
		}
		_ = about.call(6, 1)
		_ = later.call(3)
		later.release()
		about.release()
		if err == nil {
			s.addTab(tab)
		}
	})
}

// downloads tells when a file is complete, so that it gets backed up.
func (s *shell) downloads(about *object) {
	file, err := about.get(3)
	if err != nil {
		return
	}
	// The engine keeps it until it is done, and our handler with it.
	_ = file.on(7, func(from, _ uintptr) {
		if f := asObject(from); f.number(16) == 2 && s.w.sink.Saved != nil {
			go s.w.sink.Saved(f.text(15))
		}
	})
	file.release()
}

// ask sends a page a message of the Chrome DevTools Protocol.
func (v *view) ask(method, params string, done func(string, error)) {
	name, err := windows.UTF16PtrFromString(method)
	text, err2 := windows.UTF16PtrFromString(params)
	if err = errors.Join(err, err2); err != nil {
		done("", err)
		return
	}
	h := handler(func(code, answer uintptr) {
		if int32(code) < 0 {
			done("", errors.New("the page didn't answer"))
			return
		}
		done(windows.UTF16PtrToString((*uint16)(asPointer(answer))), nil)
	})
	defer h.drop()
	if err := v.page.call(askProtocol, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(h))); err != nil {
		done("", err)
	}
}
