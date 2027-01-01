package box

import (
	"context"
	"errors"
	"os"

	"github.com/bclml/yourbook/src/channel"
	"github.com/bclml/yourbook/src/media"
	"github.com/bclml/yourbook/src/talk"
	"github.com/bclml/yourbook/src/watch"
)

// Watch is what this person watches on creators' channels.
func (b *Box) Watch() *watch.Service { return b.watch }

// Channel is this person's own channel on this box, or nil. Only friends can
// see it. A channel for everyone runs on a server: see "yourbook channel".
func (b *Box) Channel() *channel.Channel {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.channel
}

func (b *Box) openChannel() error {
	if _, err := os.Stat(b.home.Path("channel")); err != nil {
		return nil // most people have none
	}
	return b.StartChannel()
}

// StartChannel makes this person's channel, or opens it.
func (b *Box) StartChannel() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.channel != nil {
		return nil
	}
	dir := b.home.Path("channel")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	c, err := channel.Open(dir, b.lock, b.owner.Name(), "")
	b.channel = c
	return err
}

// AddToChannel puts a video from the library on this person's channel, hidden
// until they choose who may watch.
func (b *Box) AddToChannel(id string) (channel.Video, error) {
	c := b.Channel()
	if c == nil {
		return channel.Video{}, errors.New("make your channel first")
	}
	item, in, err := b.OpenItem(id)
	if err != nil {
		return channel.Video{}, err
	}
	defer in.Close()
	if item.Kind != media.Video {
		return channel.Video{}, errors.New("choose a video")
	}
	v, err := c.SaveVideo("", channel.Details{Title: item.Name, Access: channel.Free, Spread: channel.SpreadLocked, Hidden: true})
	if err != nil {
		return v, err
	}
	if err := c.Import(v.ID, in, item.Size); err != nil {
		return v, errors.Join(err, c.RemoveVideo(v.ID))
	}
	return v, nil
}

// ShareVideo posts a creator's video to friends. This box keeps a copy, so they
// can watch it from here.
func (b *Box) ShareVideo(channelID, videoID, body string) (talk.Post, error) {
	link, err := b.watch.Link(channelID, videoID)
	if err != nil {
		return talk.Post{}, err
	}
	p, err := b.talk.PublishLink(body, link)
	if err == nil {
		b.watch.Spread(channelID, videoID)
	}
	return p, err
}

// OpenShared gets a video from a friend's post ready to watch.
func (b *Box) OpenShared(ctx context.Context, link talk.Link) error {
	id, err := b.watch.Follow(ctx, link.Address, true)
	if err != nil {
		return err
	}
	if id != link.Channel {
		return errors.New("that address now belongs to another channel")
	}
	return b.watch.Refresh(ctx, id)
}
