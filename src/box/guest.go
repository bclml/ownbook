package box

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path"
	"strings"
	"time"

	links "github.com/bclml/yourbook/src/guest"
	"github.com/bclml/yourbook/src/home"
	"github.com/bclml/yourbook/src/media"
)

// Guests keeps the links for people without YourBook.
func (b *Box) Guests() *links.Service { return b.links }

func (b *Box) openGuests() (err error) {
	host, _, err := net.SplitHostPort(b.opts.Listen)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); ip == nil || ip.IsUnspecified() {
		host = "0.0.0.0"
	}
	var onions links.Onions
	if b.opts.Onions != nil { // an empty Onions is not the same as no links.Onions
		onions = b.opts.Onions
	}
	b.links, err = links.Open(b.home.Path(home.GuestFile), host, b.lock, onions, b.forGuests)
	return err
}

// forGuests opens something without the place and other notes of the camera.
func (b *Box) forGuests(id string) (io.ReadSeekCloser, error) {
	i, _, err := b.item(id)
	if err != nil {
		return nil, err
	}
	if b.isYoung() {
		return nil, errYoung
	}
	if i.Kind == media.Photo || i.Kind == media.Video {
		return b.forFriends(id)
	}
	return b.justAsItIs(id)
}

// ForGuests opens something for someone without an account.
func (b *Box) ForGuests(id string) (io.ReadSeekCloser, error) { return b.forGuests(id) }

// FromGuests keeps a photo or video that a guest brought.
func (b *Box) FromGuests(ctx context.Context, name string, in io.Reader) error {
	if name = strings.TrimSpace(name); name == "" || len(name) > 250 {
		return errors.New("the file needs a name of up to 250 letters")
	}
	if k := media.KindOf(name); k != media.Photo && k != media.Video {
		return fmt.Errorf("%s is not a photo or video", name)
	}
	_, err := b.keepFile(ctx, name, ByGuests, in)
	return err
}

// LinkFor makes a link to some of the library, for hours.
func (b *Box) LinkFor(title string, items []string, hours int) (links.Link, error) {
	if b.isYoung() {
		return links.Link{}, errYoung
	}
	files := []links.File{}
	for _, id := range items {
		i, _, err := b.item(id)
		if err != nil {
			return links.Link{}, err
		}
		files = append(files, links.File{ID: id, Name: path.Base(strings.ReplaceAll(i.Name, `\`, "/")), Kind: string(i.Kind)})
	}
	return b.links.Make(title, files, hours)
}

// SetHomeOnly keeps this section inside the home network: it asks no service
// for its address, uses no Tor, and talks to friends' boxes only when they are
// on the same network. Backups and the page work as always.
func (b *Box) SetHomeOnly(on bool) error {
	same := false
	if err := b.change(func(s *settings) error { same, s.HomeOnly = s.HomeOnly == on, on; return nil }); err != nil {
		return err
	}
	if b.opts.Restart != nil && !same {
		time.AfterFunc(time.Second, b.opts.Restart) // so the page still gets its answer
	}
	return nil
}
