// Package browser opens YourBook in a window of its own, next to normal web tabs.
//
// On Windows it is a browser of its own (shell_windows.go), made with the web
// engine that comes with Windows. Elsewhere, and on a Windows without that
// engine, Edge, Chrome, Chromium, Brave or Vivaldi opens the window. Either way
// it has a separate profile: it shares no cookies, passwords or history with the
// person's other browser, and sites stay in their sandbox.
//
// YourBook asks it which pages the person stayed on and what was downloaded. To
// another browser it talks through a private pipe, which no other program can open.
//
// The messages are the Chrome DevTools Protocol.
package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	stay    = 20 * time.Second // shorter visits are not remembered
	look    = 5 * time.Second
	maxLine = 64 << 20
	answers = 20 * time.Second // a new profile takes a while on an old computer
)

// Sink gets what the person reads. It decides what is kept.
type Sink struct {
	// Seen tells if a copy of the page is wanted.
	Seen func(ctx context.Context, address, title, text string) (id string, copy bool, err error)
	// Copy gets the page as the browser saves it (MHTML).
	Copy func(ctx context.Context, id, address string, data []byte) error
	// Saved gets a finished download.
	Saved func(path string)
	// Save keeps the page at an address because the person asked for it.
	Save func(address string) error
}

// Window is a running browser.
type Window struct {
	sink Sink
	own  *shell // YourBook's own browser, or nil
	out  io.WriteCloser
	done chan struct{}

	mu      sync.Mutex
	next    int
	waiting map[int]chan answer
	tabs    map[string]*tab // by session
	files   map[string]string
	home    string // the address of YourBook itself
	context string // normal windows; others are private ones
}

type tab struct {
	target  string
	url     string
	visible time.Duration
	kept    bool
	secret  bool // the site asks not to store it
}

type answer struct {
	Result json.RawMessage
	Error  *struct{ Message string }
}

type message struct {
	ID        int             `json:"id"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params"`
	SessionID string          `json:"sessionId"`
	Result    json.RawMessage `json:"result"`
	Error     *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Extra are more options for the browser. Tests hide its window with them.
var Extra []string

// hideWindow is for tests, which must not put a window on someone's screen.
var hideWindow bool

// Hide is for tests: windows that open later stay hidden.
func Hide() {
	hideWindow = true
	Extra = []string{"--headless=new", "--disable-gpu"}
}

func newWindow(sink Sink, home string) *Window {
	return &Window{sink: sink, done: make(chan struct{}), waiting: map[int]chan answer{}, tabs: map[string]*tab{}, files: map[string]string{}, home: home}
}

// HasOwn reports whether YourBook can be a browser of its own here.
func HasOwn() bool { return own() }

// Own reports whether this is YourBook's own browser, and not a borrowed one.
func (w *Window) Own() bool { return w.own != nil }

// Open starts the browser at an address. Dir holds its profile.
//
// Some browsers are there but don't start this way: Ubuntu lets only the ones it
// knows make a sandbox, and one from its app shop can't use this folder. So the
// next one is tried when a browser closes before it answered.
func Open(dir, address string, sink Sink) (*Window, error) {
	if own() {
		if w, err := openOwn(dir, address, sink); err == nil {
			return w, nil
		}
	}
	err := errors.New("no Edge, Chrome or Chromium was found on this computer")
	for _, program := range find() {
		var w *Window
		if w, err = open(program, dir, address, sink); err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), answers)
		err = w.call(ctx, "", "Browser.getVersion", nil, nil)
		cancel()
		if err == nil || w.Running() { // a slow one is fine
			go w.follow()
			return w, nil
		}
		err = errors.New("the browser on this computer closed again at once. Try another one, such as Chrome or Edge")
	}
	return nil, err
}

func open(program, dir, address string, sink Sink) (*Window, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	args := []string{"--user-data-dir=" + dir, "--no-first-run", "--no-default-browser-check", "--disable-sync", "--remote-debugging-pipe"}
	in, out, wait, err := start(program, append(append(args, Extra...), address))
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	w := newWindow(sink, u.Host)
	w.out = out
	go w.listen(in)
	go func() {
		_ = wait() // it ends when the person closes the last window
		out.Close()
		in.Close()
	}()
	return w, nil
}

// Found reports whether there is a browser to use.
func Found() bool { return own() || len(find()) > 0 }

// Running reports whether its window is still open.
func (w *Window) Running() bool {
	select {
	case <-w.done:
		return false
	default:
		return true
	}
}

// Go opens an address in a new tab.
func (w *Window) Go(ctx context.Context, address string) error {
	return w.call(ctx, "", "Target.createTarget", map[string]any{"url": address}, nil)
}

// Close closes the browser.
func (w *Window) Close(ctx context.Context) error { return w.call(ctx, "", "Browser.close", nil, nil) }

func (w *Window) listen(in io.Reader) {
	defer close(w.done)
	r := bufio.NewReader(in)
	for {
		line, err := r.ReadSlice(0)
		whole := append([]byte(nil), line...)
		for errors.Is(err, bufio.ErrBufferFull) && len(whole) < maxLine {
			line, err = r.ReadSlice(0)
			whole = append(whole, line...)
		}
		if err != nil {
			return
		}
		var m message
		if json.Unmarshal(whole[:len(whole)-1], &m) != nil {
			continue
		}
		if m.ID != 0 {
			w.mu.Lock()
			c := w.waiting[m.ID]
			delete(w.waiting, m.ID)
			w.mu.Unlock()
			if c != nil {
				a := answer{Result: m.Result}
				if m.Error != nil {
					a.Error = &struct{ Message string }{m.Error.Message}
				}
				c <- a
			}
			continue
		}
		w.event(m)
	}
}

func (w *Window) call(ctx context.Context, session, method string, params, into any) error {
	if w.own != nil {
		data, err := w.own.ask(ctx, session, method, params)
		if err != nil || into == nil {
			return err
		}
		return json.Unmarshal(data, into)
	}
	c := make(chan answer, 1)
	w.mu.Lock()
	w.next++
	id := w.next
	w.waiting[id] = c
	m := map[string]any{"id": id, "method": method}
	if params != nil {
		m["params"] = params
	}
	if session != "" {
		m["sessionId"] = session
	}
	data, err := json.Marshal(m)
	if err == nil {
		_, err = w.out.Write(append(data, 0))
	}
	w.mu.Unlock()
	if err != nil {
		return err
	}
	select {
	case a := <-c:
		if a.Error != nil {
			return errors.New(a.Error.Message)
		}
		if into == nil {
			return nil
		}
		return json.Unmarshal(a.Result, into)
	case <-w.done:
		return errors.New("the browser was closed")
	case <-ctx.Done():
		w.mu.Lock()
		delete(w.waiting, id)
		w.mu.Unlock()
		return ctx.Err()
	}
}

type target struct {
	TargetID         string `json:"targetId"`
	Type             string `json:"type"`
	URL              string `json:"url"`
	BrowserContextID string `json:"browserContextId"`
}

func (w *Window) event(m message) {
	var p struct {
		SessionID         string `json:"sessionId"`
		TargetInfo        target `json:"targetInfo"`
		GUID              string `json:"guid"`
		SuggestedFilename string `json:"suggestedFilename"`
		State             string `json:"state"`
		FilePath          string `json:"filePath"`
		Type              string `json:"type"`
		Response          struct {
			Headers map[string]string `json:"headers"`
		} `json:"response"`
		Frame struct {
			ParentID string `json:"parentId"`
			URL      string `json:"url"`
		} `json:"frame"`
		URL string `json:"url"`
	}
	if json.Unmarshal(m.Params, &p) != nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	switch m.Method {
	case "Target.attachedToTarget":
		if w.context == "" {
			w.context = p.TargetInfo.BrowserContextID // the window YourBook opened
		}
		if p.TargetInfo.Type != "page" || p.TargetInfo.BrowserContextID != w.context {
			return // private windows are private
		}
		w.tabs[p.SessionID] = &tab{target: p.TargetInfo.TargetID, url: p.TargetInfo.URL}
		go func(session string) {
			ctx, cancel := context.WithTimeout(context.Background(), look)
			defer cancel()
			_ = w.call(ctx, session, "Page.enable", nil, nil) // the tab may be gone again
			_ = w.call(ctx, session, "Network.enable", map[string]any{"maxTotalBufferSize": 0, "maxResourceBufferSize": 0}, nil)
		}(p.SessionID)
	case "Target.detachedFromTarget":
		delete(w.tabs, p.SessionID)
	case "Network.responseReceived":
		if t := w.tabs[m.SessionID]; t != nil && p.Type == "Document" {
			for name, value := range p.Response.Headers {
				if strings.EqualFold(name, "cache-control") {
					t.secret = strings.Contains(strings.ToLower(value), "no-store")
				}
			}
		}
	case "Page.frameNavigated":
		if t := w.tabs[m.SessionID]; t != nil && p.Frame.ParentID == "" {
			t.url, t.visible, t.kept = p.Frame.URL, 0, false
		}
	case "Page.navigatedWithinDocument":
		if t := w.tabs[m.SessionID]; t != nil && p.URL != "" && strings.Split(p.URL, "#")[0] != strings.Split(t.url, "#")[0] {
			t.url, t.visible, t.kept = p.URL, 0, false
		}
	case "Browser.downloadWillBegin":
		w.files[p.GUID] = p.SuggestedFilename
	case "Browser.downloadProgress":
		name := w.files[p.GUID]
		if p.State == "inProgress" || name == "" {
			return
		}
		delete(w.files, p.GUID)
		path := p.FilePath
		if path == "" {
			if home, err := os.UserHomeDir(); err == nil {
				path = filepath.Join(home, "Downloads", filepath.Base(name))
			}
		}
		if info, err := os.Stat(path); p.State == "completed" && err == nil && info.Mode().IsRegular() && w.sink.Saved != nil {
			go w.sink.Saved(path)
		}
	}
}

// What is asked of a page that someone stayed on. The page could lie about
// itself, and only about itself.
const ask = `JSON.stringify({
	visible: document.visibilityState === "visible",
	title: document.title,
	text: (document.body ? document.body.innerText : "").slice(0, 20000),
	password: Boolean(document.querySelector("input[type=password], input[autocomplete^=cc-]")),
	live: [...document.querySelectorAll("video")].some((v) => v.duration === Infinity && !v.paused)
})`

func (w *Window) follow() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_ = w.call(ctx, "", "Browser.setDownloadBehavior", map[string]any{"behavior": "default", "eventsEnabled": true}, nil) // without it, downloads only aren't copied
	if w.call(ctx, "", "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": false, "flatten": true}, nil) != nil {
		return
	}
	for {
		select {
		case <-w.done:
			return
		case <-time.After(look):
		}
		w.mu.Lock()
		due := map[string]string{}
		for session, t := range w.tabs {
			u, err := url.Parse(t.url)
			if !t.kept && !t.secret && err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != w.home {
				due[session] = t.url
			}
		}
		w.mu.Unlock()
		for session, address := range due {
			w.visit(ctx, session, address)
		}
	}
}

func (w *Window) visit(ctx context.Context, session, address string) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var out struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	var page struct {
		Visible, Password, Live bool
		Title, Text             string
	}
	if w.call(ctx, session, "Runtime.evaluate", map[string]any{"expression": ask, "returnByValue": true}, &out) != nil || json.Unmarshal([]byte(out.Result.Value), &page) != nil || !page.Visible {
		return
	}
	w.mu.Lock()
	t := w.tabs[session]
	if t == nil || t.url != address {
		w.mu.Unlock()
		return
	}
	t.visible += look
	enough := t.visible >= stay
	t.kept = enough
	w.mu.Unlock()
	if !enough || page.Password || page.Live {
		return
	}
	id, want, err := w.sink.Seen(ctx, address, page.Title, page.Text)
	if err != nil || !want {
		return // the box may be off; the next visit counts again
	}
	var snapshot struct {
		Data string `json:"data"`
	}
	if w.call(ctx, session, "Page.captureSnapshot", map[string]any{"format": "mhtml"}, &snapshot) == nil {
		_ = w.sink.Copy(ctx, id, address, []byte(snapshot.Data)) // tried again tomorrow
	}
}
