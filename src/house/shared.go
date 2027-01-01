package house

import (
	"errors"
	"os"
	"slices"
	"time"

	"github.com/bclml/ownbook/src/albums"
	"github.com/bclml/ownbook/src/box"
)

// noticeTime is how long someone has to take their section with them, after
// whoever runs the box asks them to leave.
const noticeTime = 30 * 24 * time.Hour

const maxLimitGB = 1 << 20

func (l *list) runner(id string) error {
	if p, err := l.find(id); err != nil || !p.Runner {
		return errors.New("only the person who runs this box can do that")
	}
	return nil
}

// SetLimit says how much room someone's backups may take here. 0 is no limit.
func (h *House) SetLimit(by, id string, gb int) error {
	if gb < 0 || gb > maxLimitGB {
		return errors.New("check the limit")
	}
	return h.change(func(l *list) error {
		if err := l.runner(by); err != nil {
			return err
		}
		return l.set(id, func(p *Person) { p.LimitGB = gb })
	})
}

func (h *House) limitOf(id string) int64 {
	p, err := h.person(id)
	if err != nil {
		return 0
	}
	return int64(p.LimitGB) << 30
}

// AskToLeave gives someone notice, or takes it back.
func (h *House) AskToLeave(by, id string, on bool) error {
	return h.change(func(l *list) error {
		if err := l.runner(by); err != nil {
			return err
		}
		if by == id {
			return errors.New("to leave yourself, move your account to another box")
		}
		return l.set(id, func(p *Person) {
			p.LeaveBy = time.Time{}
			if on {
				p.LeaveBy = time.Now().Add(noticeTime).UTC()
			}
		})
	})
}

// Expel removes someone's section after their notice ran out. Their backup
// folder is left alone, so with their recovery code they still have everything.
func (h *House) Expel(by, id string) error {
	h.changing.Lock()
	defer h.changing.Unlock()
	p, err := h.person(id)
	if err != nil {
		return err
	}
	if !p.Moved && (p.LeaveBy.IsZero() || time.Now().Before(p.LeaveBy)) {
		return errors.New("they still have time to take their account with them")
	}
	section, err := h.section(id)
	if err != nil {
		return err
	}
	if err := h.change(func(l *list) error {
		if err := l.runner(by); err != nil {
			return err
		}
		if by == id || slices.ContainsFunc(l.People, func(o Person) bool { return o.Adult == id }) {
			return errors.New("this person runs the box or looks after someone on it")
		}
		l.People = slices.DeleteFunc(l.People, func(p Person) bool { return p.ID == id })
		return nil
	}); err != nil {
		return err
	}
	return errors.Join(h.stop(id), os.RemoveAll(section.Path("")))
}

// Albums lists the shared albums someone is in. One whose drive is not
// connected is left out until it is back.
func (h *House) Albums(id string) ([]albums.View, error) {
	b, err := h.Box(id)
	if err != nil {
		return nil, err
	}
	out := []albums.View{}
	for _, k := range b.AlbumKeys() {
		a, err := h.albums.Open(k)
		if err != nil {
			continue
		}
		if v, err := a.See(id); err == nil {
			out = append(out, v)
		}
	}
	return out, nil
}

// Album opens one album for someone who has its key.
func (h *House) Album(id, album string) (*albums.Album, *box.Box, error) {
	b, err := h.Box(id)
	if err != nil {
		return nil, nil, err
	}
	for _, k := range b.AlbumKeys() {
		if k.ID == album {
			a, err := h.albums.Open(k)
			return a, b, err
		}
	}
	return nil, nil, errors.New("you are not in this album")
}

// NewAlbum makes a shared album.
func (h *House) NewAlbum(id, name string) (string, error) {
	b, err := h.Box(id)
	if err != nil {
		return "", err
	}
	p, err := h.person(id)
	if err != nil {
		return "", err
	}
	dir, err := b.AlbumPlace()
	if err != nil {
		return "", err
	}
	k, err := h.albums.Create(dir, name, albums.Member{ID: id, Name: p.Name})
	if err != nil {
		return "", err
	}
	return k.ID, b.KeepAlbumKey(k)
}

// LetIn lets others on this box into an album. They must be signed in,
// because nobody else can put the key in their section.
func (h *House) LetIn(by, album string, people []string) error {
	a, b, err := h.Album(by, album)
	if err != nil {
		return err
	}
	keys := b.AlbumKeys()
	k := keys[slices.IndexFunc(keys, func(k albums.Key) bool { return k.ID == album })]
	for _, id := range people {
		p, err := h.person(id)
		if err != nil {
			return err
		}
		other, err := h.Box(id)
		if err != nil {
			return errors.New(p.Name + " has to sign in on this box first")
		}
		if err := a.Join(by, albums.Member{ID: id, Name: p.Name}); err != nil {
			return err
		}
		if err := other.KeepAlbumKey(k); err != nil {
			return err
		}
	}
	return nil
}

// LeaveAlbum takes someone out of an album.
func (h *House) LeaveAlbum(by, album, who string) error {
	a, _, err := h.Album(by, album)
	if err != nil {
		return err
	}
	if err := a.Leave(by, who); err != nil {
		return err
	}
	if b, err := h.Box(who); err == nil {
		return b.DropAlbumKey(album)
	}
	return nil
}

// leavingAlbums is for someone who moves to another box. The result takes them
// out of every album, once the move has worked.
func (h *House) leavingAlbums(id string) func() {
	b, err := h.Box(id)
	if err != nil {
		return func() {}
	}
	keys := b.AlbumKeys()
	return func() {
		for _, k := range keys {
			if a, err := h.albums.Open(k); err == nil {
				a.Leave(id, id) // being out already is fine
			}
		}
	}
}
