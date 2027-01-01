package box

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/library"
	"github.com/bclml/yourbook/src/media"
	"github.com/bclml/yourbook/src/servers"
)

// Folders on servers and network drives can be shown in the library without
// copying them. The box keeps a list and small pictures, so they still show
// while the server is off.

const (
	lookEvery   = 6 * time.Hour
	retryEvery  = 10 * time.Minute
	maxServers  = 50
	listLabel   = "ownbook server list"
	saveDrawn   = 200 // small pictures made between saves
	maxNameSize = 60
)

// Server is a folder that is shown but not copied.
type Server struct {
	Folder string `json:"folder"`
	Name   string `json:"name"`
	Paused bool   `json:"paused,omitempty"` // what is known still shows
}

// ServerStatus is a Server as the owner sees it.
type ServerStatus struct {
	Server
	Files   int       `json:"files"`
	Skipped int       `json:"skipped"`
	Looked  time.Time `json:"looked"`
	Busy    bool      `json:"busy"`
	Problem string    `json:"problem,omitempty"`
}

// serverState is what is known about a server while the box runs.
type serverState struct {
	list    servers.List
	tried   time.Time
	busy    bool
	problem string
	version int // changes with the list
}

func (b *Box) listFile(folder string) string {
	sum := sha256.Sum256([]byte(folder))
	return b.home.Path("server-" + hex.EncodeToString(sum[:8]) + ".list")
}

// loadServers reads the lists from the last run.
func (b *Box) loadServers() {
	for _, s := range b.settings.Servers {
		state := &serverState{}
		// A damaged list only means looking again.
		if data, err := b.lock.Read(b.listFile(s.Folder), listLabel); err == nil {
			if json.Unmarshal(data, &state.list) != nil {
				state.list = servers.List{}
			}
		}
		b.servers[s.Folder] = state
	}
}

// AddServer shows a folder in the library and leaves its files where they are.
func (b *Box) AddServer(folder, name string) error {
	if !filepath.IsAbs(folder) {
		return errors.New(`write the full path, such as \\server\photos`)
	}
	folder = filepath.Clean(folder)
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		return fmt.Errorf("%q can't be opened; check that the server is on and that this computer is signed in to it", folder)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = strings.Trim(filepath.ToSlash(folder), "/")
		name = cmp.Or(name[strings.LastIndex(name, "/")+1:], folder)
	}
	if r := []rune(name); len(r) > maxNameSize {
		name = string(r[:maxNameSize])
	}
	err := b.change(func(st *settings) error {
		if slices.ContainsFunc(st.Servers, func(s Server) bool { return s.Folder == folder }) {
			return errors.New("this folder is already shown")
		}
		if slices.Contains(st.Backup.Folders, folder) {
			return errors.New("this folder is already backed up, so it is in your library")
		}
		if len(st.Servers) >= maxServers {
			return fmt.Errorf("you can show up to %d folders", maxServers)
		}
		names := map[string]bool{library.HomeName: true}
		for _, s := range st.Servers {
			names[s.Name] = true
		}
		for plain, n := name, 2; names[name]; n++ {
			name = fmt.Sprintf("%s %d", plain, n)
		}
		st.Servers = append(st.Servers, Server{Folder: folder, Name: name})
		return nil
	})
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.servers[folder] = &serverState{}
	b.mu.Unlock()
	b.LookAgain()
	return nil
}

// RemoveServer stops showing a folder. The files there are not touched.
func (b *Box) RemoveServer(folder string) error {
	err := b.change(func(st *settings) error {
		before := len(st.Servers)
		st.Servers = slices.DeleteFunc(st.Servers, func(s Server) bool { return s.Folder == folder })
		if len(st.Servers) == before {
			return errors.New("this folder is not shown")
		}
		return nil
	})
	if err != nil {
		return err
	}
	b.mu.Lock()
	delete(b.servers, folder)
	b.mu.Unlock()
	if err := os.Remove(b.listFile(folder)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// PauseServer stops looking at a server, or carries on. A pause takes effect
// after the picture in hand.
func (b *Box) PauseServer(folder string, paused bool) error {
	err := b.change(func(st *settings) error {
		i := slices.IndexFunc(st.Servers, func(s Server) bool { return s.Folder == folder })
		if i < 0 {
			return errors.New("this folder is not shown")
		}
		st.Servers = slices.Clone(st.Servers)
		st.Servers[i].Paused = paused
		return nil
	})
	if err == nil && !paused {
		b.LookAgain()
	}
	return err
}

// pausedServer is for a caller that holds mu.
func (b *Box) pausedServer(folder string) bool {
	return slices.ContainsFunc(b.settings.Servers, func(s Server) bool { return s.Folder == folder && s.Paused })
}

// LookAgain looks at every server soon.
func (b *Box) LookAgain() {
	b.mu.Lock()
	for _, s := range b.servers {
		s.tried = time.Time{}
	}
	b.mu.Unlock()
	select {
	case b.lookNow <- struct{}{}:
	default:
	}
}

// serverStatus is for Status. The caller holds mu.
func (b *Box) serverStatus() []ServerStatus {
	out := []ServerStatus{}
	for _, s := range b.settings.Servers {
		state := b.servers[s.Folder]
		if state == nil {
			state = &serverState{}
		}
		out = append(out, ServerStatus{
			Server: s, Files: len(state.list.Files), Skipped: state.list.Skipped,
			Looked: state.list.Looked, Busy: state.busy, Problem: state.problem,
		})
	}
	return out
}

func (b *Box) serverLoop(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		b.mu.Lock()
		var due []Server
		for _, s := range b.settings.Servers {
			state, wait := b.servers[s.Folder], lookEvery
			if state == nil || s.Paused {
				continue
			}
			if state.problem != "" {
				wait = retryEvery
			}
			if time.Since(state.tried) >= wait {
				due = append(due, s)
			}
		}
		b.mu.Unlock()
		for _, s := range due {
			b.look(ctx, s)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-b.lookNow:
		}
	}
}

// look updates the list of one server, then makes its small pictures.
func (b *Box) look(ctx context.Context, s Server) {
	b.mu.Lock()
	state := b.servers[s.Folder]
	if state == nil || ctx.Err() != nil {
		b.mu.Unlock()
		return
	}
	state.busy, state.tried = true, time.Now()
	previous := state.list
	b.mu.Unlock()

	b.reconnect(s.Folder)
	list, err := servers.Look(ctx, s.Folder, previous)
	if err == nil {
		b.keepList(s, state, list)
		err = b.drawAll(ctx, s, state, list)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	state.busy, state.problem = false, ""
	if err != nil && ctx.Err() == nil {
		state.problem = err.Error()
	}
}

// keepList uses a new list and saves it, unless the server was removed.
func (b *Box) keepList(s Server, state *serverState, list servers.List) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.servers[s.Folder] != state {
		return
	}
	state.list = list
	state.version++
	data, err := json.Marshal(list)
	if err == nil {
		err = b.lock.Write(b.listFile(s.Folder), listLabel, data)
	}
	if err != nil {
		b.log.Warn("save the list of a server", "error", err)
	}
}

// drawAll makes small pictures one at a time, so that a big collection doesn't
// slow down the server. It carries on after a restart.
func (b *Box) drawAll(ctx context.Context, s Server, state *serverState, list servers.List) error {
	store, err := b.mainStore()
	if err != nil {
		return err
	}
	list.Files = slices.Clone(list.Files) // the library reads the other one
	made := 0
	for n, f := range list.Files {
		b.mu.Lock()
		gone := b.servers[s.Folder] != state || b.pausedServer(s.Folder)
		b.mu.Unlock()
		if gone || ctx.Err() != nil {
			break
		}
		if f.Drawn || media.KindOf(f.Path) != media.Photo {
			continue
		}
		in, err := servers.Open(s.Folder, f)
		if err != nil {
			if _, off := os.Stat(s.Folder); off != nil {
				b.keepList(s, state, list)
				return err
			}
			continue
		}
		_, err = store.Cached("small/"+library.ServerID(s.Folder, f), func() ([]byte, error) { return media.Small(in) })
		in.Close()
		list.Files[n].Drawn = err == nil || errors.Is(err, media.ErrCannotDraw)
		if made++; made%saveDrawn == 0 {
			b.keepList(s, state, list)
			list.Files = slices.Clone(list.Files)
		}
	}
	if made > 0 {
		b.keepList(s, state, list)
	}
	return nil
}

// shownServers gives the library what to show, and a key that changes with it.
func (b *Box) shownServers() (out []library.Server, key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range b.settings.Servers {
		if state := b.servers[s.Folder]; state != nil {
			out = append(out, library.Server{Name: s.Name, Folder: s.Folder, Files: state.list.Files})
			key += fmt.Sprintf(" %s %p %d", s.Folder, state, state.version)
		}
	}
	return out, key
}

// open reads an item from the backup, or from the server it stays on.
func (b *Box) open(i *library.Item, store *backup.Store) (io.ReadSeekCloser, error) {
	if folder, f, ok := i.OnServer(); ok {
		return servers.Open(folder, f)
	}
	return stored{store.Open(i.File())}, nil
}

type stored struct{ *backup.Reader }

func (stored) Close() error { return nil }
