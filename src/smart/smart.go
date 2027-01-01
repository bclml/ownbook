// Package smart switches lights and plugs at home, straight over the home
// network. Nothing goes through a maker's cloud, so it also works without
// internet. It knows Shelly, Tasmota, WLED, Philips Hue bridges, and Home
// Assistant, which in turn knows nearly everything else.
package smart

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/netinfo"
	"github.com/bclml/yourbook/src/store"
)

const (
	shelly1   = "shelly"  // older ones
	shelly2   = "shelly2" // Plus, Pro and later
	tasmota   = "tasmota"
	wled      = "wled"
	hue       = "hue"
	assistant = "homeassistant"

	maxThings  = 500
	maxAnswer  = 4 << 20
	maxScenes  = 100
	scanAtOnce = 48
)

// Thing is a light, plug or other switch.
type Thing struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Address string `json:"address"` // of the device or its bridge
	Part    string `json:"part,omitempty"`
	Dims    bool   `json:"dims,omitempty"`
	Hidden  bool   `json:"hidden,omitempty"`
}

// Scene switches several things at once.
type Scene struct {
	Name string `json:"name"`
	Do   []Do   `json:"do"`
}

// Do is what happens to one thing.
type Do struct {
	ID     string `json:"id"`
	On     bool   `json:"on"`
	Bright int    `json:"bright,omitempty"` // 1 to 100, or 0 to leave it
}

type state struct {
	Things []Thing           `json:"things"`
	Scenes []Scene           `json:"scenes"`
	Keys   map[string]string `json:"keys"` // for bridges, by address
}

// Home holds the household's things.
type Home struct {
	path string

	mu    sync.Mutex
	state state
}

// Open reads what was found earlier. The file isn't locked, because it belongs
// to the whole house. Its keys only work at home.
func Open(path string) *Home {
	h := &Home{path: path}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &h.state) // then they have to be found again
	}
	if h.state.Keys == nil {
		h.state.Keys = map[string]string{}
	}
	return h
}

func (h *Home) save() error { // the caller holds mu
	data, err := json.Marshal(h.state)
	if err != nil {
		return err
	}
	return store.Replace(h.path, data)
}

// List gives the things and scenes.
func (h *Home) List() ([]Thing, []Scene) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]Thing{}, h.state.Things...), append([]Scene{}, h.state.Scenes...)
}

// Only addresses at home are ever spoken to, and nothing is followed elsewhere.
var local = &http.Client{
	Timeout:       6 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		d := net.Dialer{Timeout: 2 * time.Second}
		conn, err := d.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		at, err := netip.ParseAddrPort(conn.RemoteAddr().String())
		if err != nil || !at.Addr().Unmap().IsPrivate() && !at.Addr().IsLinkLocalUnicast() {
			conn.Close()
			return nil, errors.New("that is not at home")
		}
		return conn, nil
	}},
}

func ask(ctx context.Context, method, address, key string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	res, err := local.Do(req)
	if err != nil {
		return errors.New("it doesn't answer. Is it plugged in?")
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		if res.StatusCode == http.StatusUnauthorized {
			return errors.New("it asks for a password, or the key is wrong")
		}
		return fmt.Errorf("it refused (%d)", res.StatusCode)
	}
	if out == nil {
		_, err = io.Copy(io.Discard, io.LimitReader(res.Body, maxAnswer))
		return err
	}
	return json.NewDecoder(io.LimitReader(res.Body, maxAnswer)).Decode(out)
}

// Find asks each address at home whether it is something known. It only looks,
// and changes nothing.
func (h *Home) Find(ctx context.Context) ([]Thing, error) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	var mu sync.Mutex
	found, slots := []Thing{}, make(chan struct{}, scanAtOnce)
	var work sync.WaitGroup
	for _, n := range netinfo.Addresses() {
		if !n.Addr().Is4() || !n.Addr().IsPrivate() || n.Bits() < 22 || n.Bits() > 30 {
			continue
		}
		for a := n.Masked().Addr().Next(); n.Contains(a); a = a.Next() {
			slots <- struct{}{}
			work.Go(func() {
				defer func() { <-slots }()
				ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				d := net.Dialer{Timeout: 1200 * time.Millisecond}
				conn, err := d.DialContext(ctx, "tcp", netip.AddrPortFrom(a, 80).String())
				if err != nil {
					return
				}
				conn.Close()
				things := look(ctx, a.String())
				mu.Lock()
				found = append(found, things...)
				mu.Unlock()
			})
		}
	}
	work.Wait()
	return h.add(found)
}

// add keeps the names people gave.
func (h *Home) add(found []Thing) ([]Thing, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, t := range found {
		t.Name = clean(t.Name)
		if i := slices.IndexFunc(h.state.Things, func(o Thing) bool { return o.ID == t.ID }); i >= 0 {
			h.state.Things[i].Address, h.state.Things[i].Dims = t.Address, t.Dims
		} else if len(h.state.Things) < maxThings {
			h.state.Things = append(h.state.Things, t)
		}
	}
	slices.SortFunc(h.state.Things, func(a, b Thing) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return append([]Thing{}, h.state.Things...), h.save()
}

func clean(s string) string {
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ")
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80])
	}
	return cmp.Or(s, "Without a name")
}

func look(ctx context.Context, at string) []Thing {
	base := "http://" + at
	var s struct {
		Type, MAC, ID, Name, App string
		Gen, NumOutputs          int
	}
	var raw map[string]any
	if ask(ctx, "GET", base+"/shelly", "", nil, &raw) == nil {
		text := func(k string) string { v, _ := raw[k].(string); return v }
		s.MAC, s.ID, s.Name, s.App, s.Type = text("mac"), text("id"), text("name"), text("app"), text("type")
		if s.MAC != "" {
			return shellies(ctx, base, at, s.MAC, cmp.Or(s.Name, s.ID, s.Type, "Shelly"), raw["gen"] != nil)
		}
	}
	var w struct{ Brand, Name, MAC string }
	if ask(ctx, "GET", base+"/json/info", "", nil, &w) == nil && w.Brand == "WLED" {
		return []Thing{{ID: wled + w.MAC, Name: w.Name, Kind: wled, Address: at, Dims: true}}
	}
	var t struct {
		StatusNET struct{ Hostname, Mac string }
		Status    struct {
			DeviceName   string
			FriendlyName []string
		}
	}
	if ask(ctx, "GET", base+"/cm?cmnd=Status%200", "", nil, &t) == nil && t.StatusNET.Mac != "" {
		out := []Thing{}
		for i, name := range t.Status.FriendlyName {
			out = append(out, Thing{ID: fmt.Sprint(tasmota, t.StatusNET.Mac, "-", i+1), Name: cmp.Or(name, t.Status.DeviceName), Kind: tasmota, Address: at, Part: strconv.Itoa(i + 1)})
		}
		return out
	}
	return nil
}

func shellies(ctx context.Context, base, at, mac, name string, newer bool) []Thing {
	out := []Thing{}
	if newer {
		var parts map[string]json.RawMessage
		if ask(ctx, "GET", base+"/rpc/Shelly.GetConfig", "", nil, &parts) != nil {
			return out
		}
		for key, data := range parts {
			kind, n, ok := strings.Cut(key, ":")
			if !ok || kind != "switch" && kind != "light" {
				continue
			}
			var c struct{ Name string }
			_ = json.Unmarshal(data, &c) // most have no name
			out = append(out, Thing{ID: shelly2 + mac + "-" + key, Name: cmp.Or(c.Name, strings.TrimSpace(name+" "+strings.TrimPrefix(n, "0"))), Kind: shelly2, Address: at, Part: key, Dims: kind == "light"})
		}
		return out
	}
	var s struct {
		Name   string
		Relays []struct{ Name string }
		Lights []struct{ Name string }
	}
	if ask(ctx, "GET", base+"/settings", "", nil, &s) != nil {
		return out
	}
	for i, r := range s.Relays {
		out = append(out, Thing{ID: fmt.Sprint(shelly1, mac, "-r", i), Name: cmp.Or(r.Name, s.Name, name), Kind: shelly1, Address: at, Part: fmt.Sprint("relay/", i)})
	}
	for i, l := range s.Lights {
		out = append(out, Thing{ID: fmt.Sprint(shelly1, mac, "-l", i), Name: cmp.Or(l.Name, s.Name, name), Kind: shelly1, Address: at, Part: fmt.Sprint("light/", i), Dims: true})
	}
	return out
}

var host = regexp.MustCompile(`^[a-zA-Z0-9.-]{1,253}(:\d{1,5})?$`)

// Bridge connects a Hue bridge, whose button was just pressed, or Home
// Assistant, with a key that the person made there.
func (h *Home) Bridge(ctx context.Context, kind, address, key string) ([]Thing, error) {
	address = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(address), "http://"), "/")
	if !host.MatchString(address) {
		return nil, errors.New("enter its address at home, such as 192.168.1.20")
	}
	found := []Thing{}
	switch kind {
	case hue:
		var out []struct {
			Success struct{ Username string }
			Error   struct{ Description string }
		}
		if err := ask(ctx, "POST", "http://"+address+"/api", "", map[string]string{"devicetype": "yourbook#box"}, &out); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[0].Success.Username == "" {
			return nil, errors.New("press the round button on the bridge, and try again within 30 seconds")
		}
		key = out[0].Success.Username
		var lights map[string]struct {
			Name, UniqueID string
			State          map[string]any
		}
		if err := ask(ctx, "GET", "http://"+address+"/api/"+key+"/lights", "", nil, &lights); err != nil {
			return nil, err
		}
		for n, l := range lights {
			_, dims := l.State["bri"]
			found = append(found, Thing{ID: hue + cmp.Or(l.UniqueID, address+n), Name: l.Name, Kind: hue, Address: address, Part: n, Dims: dims})
		}
	case assistant:
		if !strings.Contains(address, ":") {
			address += ":8123"
		}
		key = strings.TrimSpace(key)
		var all []struct {
			EntityID   string         `json:"entity_id"`
			Attributes map[string]any `json:"attributes"`
		}
		if err := ask(ctx, "GET", "http://"+address+"/api/states", key, nil, &all); err != nil {
			return nil, err
		}
		for _, e := range all {
			kind, _, _ := strings.Cut(e.EntityID, ".")
			// Locks, doors and alarms are left out on purpose: a misheard
			// word must never open a house.
			if !slices.Contains([]string{"light", "switch", "fan", "scene", "input_boolean"}, kind) {
				continue
			}
			name, _ := e.Attributes["friendly_name"].(string)
			found = append(found, Thing{ID: assistant + e.EntityID, Name: cmp.Or(name, e.EntityID), Kind: assistant, Address: address, Part: e.EntityID, Dims: kind == "light"})
		}
	default:
		return nil, errors.New("unknown kind")
	}
	h.mu.Lock()
	h.state.Keys[address] = key
	h.mu.Unlock()
	return h.add(found)
}

// Change renames or hides a thing. Without a name, it is forgotten.
func (h *Home) Change(id, name string, hidden bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	i := slices.IndexFunc(h.state.Things, func(t Thing) bool { return t.ID == id })
	if i < 0 {
		return errors.New("that is gone")
	}
	if strings.TrimSpace(name) == "" {
		h.state.Things = slices.Delete(h.state.Things, i, i+1)
	} else {
		h.state.Things[i].Name, h.state.Things[i].Hidden = clean(name), hidden
	}
	return h.save()
}

// SetScene saves a scene. One without anything to do is deleted.
func (h *Home) SetScene(s Scene) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	s.Name = clean(s.Name)
	h.state.Scenes = slices.DeleteFunc(h.state.Scenes, func(o Scene) bool { return strings.EqualFold(o.Name, s.Name) })
	if len(s.Do) > 0 {
		if len(h.state.Scenes) >= maxScenes || len(s.Do) > maxThings {
			return errors.New("there is no room for more scenes")
		}
		h.state.Scenes = append(h.state.Scenes, s)
	}
	return h.save()
}

// Switch does it, and tells what failed.
func (h *Home) Switch(ctx context.Context, all []Do) error {
	var mu sync.Mutex
	var work sync.WaitGroup
	problems := []error{}
	slots := make(chan struct{}, 12)
	for _, d := range all {
		h.mu.Lock()
		i := slices.IndexFunc(h.state.Things, func(t Thing) bool { return t.ID == d.ID })
		var t Thing
		if i >= 0 {
			t = h.state.Things[i]
		}
		key := h.state.Keys[t.Address]
		h.mu.Unlock()
		if i < 0 {
			problems = append(problems, errors.New("something is gone"))
			continue
		}
		work.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if err := t.set(ctx, key, d); err != nil {
				mu.Lock()
				problems = append(problems, fmt.Errorf("%s: %w", t.Name, err))
				mu.Unlock()
			}
		})
	}
	work.Wait()
	return errors.Join(problems...)
}

func (t Thing) set(ctx context.Context, key string, d Do) error {
	base, bright := "http://"+t.Address, max(0, min(100, d.Bright))
	if !t.Dims {
		bright = 0
	}
	word := map[bool]string{true: "on", false: "off"}[d.On]
	switch t.Kind {
	case shelly1:
		q := url.Values{"turn": {word}}
		if bright > 0 && d.On {
			q.Set("brightness", strconv.Itoa(bright))
		}
		return ask(ctx, "GET", base+"/"+t.Part+"?"+q.Encode(), "", nil, nil)
	case shelly2:
		kind, n, _ := strings.Cut(t.Part, ":")
		id, err := strconv.Atoi(n)
		if err != nil {
			return err
		}
		in := map[string]any{"id": id, "on": d.On}
		if bright > 0 && d.On {
			in["brightness"] = bright
		}
		return ask(ctx, "POST", base+"/rpc/"+map[string]string{"switch": "Switch", "light": "Light"}[kind]+".Set", "", in, nil)
	case tasmota:
		return ask(ctx, "GET", base+"/cm?cmnd="+url.QueryEscape("Power"+t.Part+" "+word), "", nil, nil)
	case wled:
		in := map[string]any{"on": d.On}
		if bright > 0 && d.On {
			in["bri"] = bright * 255 / 100
		}
		return ask(ctx, "POST", base+"/json/state", "", in, nil)
	case hue:
		in := map[string]any{"on": d.On}
		if bright > 0 && d.On {
			in["bri"] = bright * 254 / 100
		}
		var out []struct {
			Error *struct{ Description string }
		}
		if err := ask(ctx, "PUT", base+"/api/"+key+"/lights/"+t.Part+"/state", "", in, &out); err != nil {
			return err
		}
		for _, o := range out {
			if o.Error != nil {
				return errors.New(o.Error.Description)
			}
		}
		return nil
	case assistant:
		in := map[string]any{"entity_id": t.Part}
		if bright > 0 && d.On {
			in["brightness_pct"] = bright
		}
		kind, _, _ := strings.Cut(t.Part, ".")
		if kind == "scene" && !d.On {
			return errors.New("a scene can only be turned on")
		}
		return ask(ctx, "POST", base+"/api/services/"+kind+"/turn_"+word, key, in, nil)
	}
	return errors.New("unknown kind")
}
