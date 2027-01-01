package channel

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/media"
	"github.com/bclml/yourbook/src/store"
)

// Every video is stored locked, in pieces, with its own key. The channel signs
// the list of pieces. So a friend's box can pass pieces on without being able
// to change them or, for a paid video, to watch them: the key only comes from
// the channel, to people who may watch.

// PieceSize is how a video is split.
const PieceSize = 1 << 20

const (
	maxVideo = 64 << 30
	maxThumb = 1 << 20
)

// Access says who may watch.
const (
	Free    = "free"
	Buy     = "buy"     // pay for this one
	Members = "members" // any subscription
	Either  = "either"  // pay for this one, or subscribe
)

// Spread says what viewers' boxes may pass on.
const (
	SpreadFree   = "free"   // and watch without asking the channel
	SpreadLocked = "locked" // but the key comes from the channel
	SpreadNever  = "never"
)

// Shown is what everyone can see of a video.
type Shown struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	About    string    `json:"about"`
	Added    time.Time `json:"added"`
	Size     int64     `json:"size"`
	Type     string    `json:"type"`
	Seconds  int       `json:"seconds"`
	Access   string    `json:"access"`
	Price    int64     `json:"price"` // in cents
	Days     int       `json:"days"`  // how long a purchase lasts, 0 for good
	Ads      bool      `json:"ads"`
	Spread   string    `json:"spread"`
	KeepDays int       `json:"keepDays"` // longest a viewer's box keeps it, 0 for no limit
	Networks bool      `json:"networks"` // also for members of the creator's networks
	Playlist string    `json:"playlist,omitempty"`
	Pick     bool      `json:"pick,omitempty"` // the creator recommends it
	List     string    `json:"list"`           // hash of the list of pieces
	Thumb    bool      `json:"thumb"`
}

// Video is one the channel has.
type Video struct {
	Shown
	Key     []byte `json:"key"`
	Ready   bool   `json:"ready"`
	Hidden  bool   `json:"hidden"`
	Sponsor string `json:"sponsor"` // set for an ad
	Link    string `json:"link"`    // where an ad leads
}

// Pieces is the signed list of a video's pieces.
type Pieces struct {
	Video string   `json:"video"`
	Size  int64    `json:"size"`
	Sums  []string `json:"sums"` // of the locked pieces
}

func (c *Channel) file(id, ending string) string { return filepath.Join(c.dir, "videos", id+ending) }

// Keystream locks and unlocks part of a video. Each video has its own key, and
// its content never changes, so no part of the stream is used twice.
func Keystream(key []byte, at int64, data []byte) error {
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	var iv [aes.BlockSize]byte
	binary.BigEndian.PutUint64(iv[8:], uint64(at/aes.BlockSize))
	stream := cipher.NewCTR(block, iv[:])
	skip := make([]byte, at%aes.BlockSize)
	stream.XORKeyStream(skip, skip)
	stream.XORKeyStream(data, data)
	return nil
}

// Details are what the creator chooses for a video.
type Details struct {
	Title    string `json:"title"`
	About    string `json:"about"`
	Access   string `json:"access"`
	Price    int64  `json:"price"`
	Days     int    `json:"days"`
	Ads      bool   `json:"ads"`
	Spread   string `json:"spread"`
	KeepDays int    `json:"keepDays"`
	Playlist string `json:"playlist"`
	Pick     bool   `json:"pick"`
	Networks bool   `json:"networks"`
	Hidden   bool   `json:"hidden"`
	Sponsor  string `json:"sponsor"`
	Link     string `json:"link"`
}

func (d *Details) check() (err error) {
	if d.Title, err = text("the title", d.Title, 150, true); err != nil {
		return err
	}
	if d.About, err = text("the description", d.About, maxAbout, false); err != nil {
		return err
	}
	if d.Sponsor, err = text("the sponsor", d.Sponsor, maxName, false); err != nil {
		return err
	}
	if d.Access != Free && d.Access != Buy && d.Access != Members && d.Access != Either {
		return errors.New("choose who may watch")
	}
	if d.Access == Free || d.Access == Members {
		d.Price = 0
	} else if d.Price == 0 {
		return errors.New("set a price")
	}
	if err := checkPrice(d.Price); err != nil {
		return err
	}
	if d.Spread != SpreadFree && d.Spread != SpreadLocked && d.Spread != SpreadNever {
		return errors.New("choose how the video may spread")
	}
	if d.Spread == SpreadFree && d.Access != Free {
		d.Spread = SpreadLocked // a paid video is only ever passed on locked
	}
	if d.Playlist, err = text("the playlist", d.Playlist, maxName, false); err != nil {
		return err
	}
	if d.Days < 0 || d.Days > 3650 || d.KeepDays < 0 || d.KeepDays > 3650 {
		return errors.New("check the number of days")
	}
	if d.Link != "" {
		u, err := url.Parse(d.Link)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return errors.New("the sponsor's link must start with https://")
		}
	}
	return nil
}

// SaveVideo changes a video, or starts a new one if id is empty.
func (c *Channel) SaveVideo(id string, d Details) (Video, error) {
	if err := d.check(); err != nil {
		return Video{}, err
	}
	var out Video
	err := c.change(func(s *state) error {
		v := s.Videos[id]
		if id == "" {
			v = &Video{Shown: Shown{ID: rand.Text(), Added: time.Now().UTC()}, Key: make([]byte, 32)}
			rand.Read(v.Key)
			s.Videos[v.ID] = v
		} else if v == nil {
			return errors.New("no such video")
		}
		v.Title, v.About, v.Access, v.Price, v.Days = d.Title, d.About, d.Access, d.Price, d.Days
		v.Ads, v.Spread, v.KeepDays, v.Networks = d.Ads, d.Spread, d.KeepDays, d.Networks
		v.Playlist, v.Pick = d.Playlist, d.Pick
		v.Hidden, v.Sponsor, v.Link = d.Hidden, d.Sponsor, d.Link
		out = *v
		return nil
	})
	return out, err
}

// RemoveVideo takes a video away for good, here and on boxes that kept a copy
// and next ask about it.
func (c *Channel) RemoveVideo(id string) error {
	if err := c.change(func(s *state) error {
		if s.Videos[id] == nil {
			return errors.New("no such video")
		}
		delete(s.Videos, id)
		return nil
	}); err != nil {
		return err
	}
	var errs []error
	for _, ending := range []string{".locked", ".pieces", ".jpg", ".part"} {
		if err := os.Remove(c.file(id, ending)); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (c *Channel) video(id string) (Video, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v := c.s.Videos[id]; v != nil {
		return *v, nil
	}
	return Video{}, errors.New("no such video")
}

// PutPart adds the next part of an upload. It answers how much is there, so an
// upload that broke off can go on from that point.
func (c *Channel) PutPart(id string, at int64, in io.Reader) (int64, error) {
	v, err := c.video(id)
	if err != nil {
		return 0, err
	}
	if v.Ready {
		return 0, errors.New("this video is already complete")
	}
	if err := os.MkdirAll(filepath.Join(c.dir, "videos"), 0o700); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(c.file(id, ".part"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	have, err := f.Seek(0, io.SeekEnd)
	if err != nil || in == nil || at != have {
		return have, err // the sender goes on from here
	}
	n, err := io.Copy(f, io.LimitReader(in, maxVideo-have))
	return have + n, errors.Join(err, f.Close())
}

// Finish checks and locks an uploaded video, and shows it to viewers.
func (c *Channel) Finish(id string) error {
	part := c.file(id, ".part")
	f, err := os.Open(part)
	if err != nil {
		return errors.New("nothing was uploaded")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if err := c.Import(id, f, info.Size()); err != nil {
		return err
	}
	return errors.Join(f.Close(), os.Remove(part))
}

// Import locks a video, and shows it to viewers. Notes a camera left in it,
// such as the place, are left out.
func (c *Channel) Import(id string, in io.ReadSeeker, size int64) error {
	v, err := c.video(id)
	if err != nil {
		return err
	}
	start := make([]byte, 512)
	n, err := io.ReadFull(in, start)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return errors.New("this file is empty")
	}
	kind := http.DetectContentType(start[:n])
	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return err
	}
	var content io.Reader = in
	switch {
	case kind == "video/webm":
	case n > 12 && string(start[4:8]) == "ftyp":
		kind = "video/mp4"
		if content, err = media.MovieForFriends(in, size); err != nil {
			return err
		}
	default:
		return errors.New("use an MP4 or WebM video, which every browser can play")
	}
	if err := os.MkdirAll(filepath.Join(c.dir, "videos"), 0o700); err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Join(c.dir, "videos"), "new-")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	defer out.Close()
	list := Pieces{Video: id}
	for buf := make([]byte, PieceSize); ; {
		n, err := io.ReadFull(content, buf)
		if n > 0 {
			piece := buf[:n]
			if err := Keystream(v.Key, list.Size, piece); err != nil {
				return err
			}
			if _, err := out.Write(piece); err != nil {
				return err
			}
			sum := sha256.Sum256(piece)
			list.Sums = append(list.Sums, hex.EncodeToString(sum[:]))
			list.Size += int64(n)
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	if list.Size != size || size == 0 {
		return errors.New("the video changed while it was read")
	}
	if err := errors.Join(out.Sync(), out.Close()); err != nil {
		return err
	}
	c.mu.Lock()
	signed, err := c.sign("pieces", list)
	c.mu.Unlock()
	if err != nil {
		return err
	}
	data, err := json.Marshal(signed)
	if err != nil {
		return err
	}
	if err := os.WriteFile(c.file(id, ".pieces"), data, 0o600); err != nil {
		return err
	}
	if err := store.Again(func() error { return os.Rename(out.Name(), c.file(id, ".locked")) }); err != nil {
		return err
	}
	return c.change(func(s *state) error {
		v := s.Videos[id]
		if v == nil {
			return errors.New("the video was removed")
		}
		v.Ready, v.Type, v.Size, v.List = true, kind, list.Size, ListSum(signed)
		return nil
	})
}

// ListSum names one exact list of pieces.
func ListSum(s Signed) string {
	sum := sha256.Sum256(s.Data)
	return hex.EncodeToString(sum[:])
}

// SetThumb stores a video's picture and length, which the creator's browser
// takes from the video.
func (c *Channel) SetThumb(id string, seconds int, picture []byte) error {
	if seconds < 0 || seconds > 1_000_000 || len(picture) > maxThumb {
		return errors.New("that picture is too big")
	}
	if len(picture) > 0 && http.DetectContentType(picture) != "image/jpeg" {
		return errors.New("the picture must be a JPEG")
	}
	if _, err := c.video(id); err != nil {
		return err
	}
	if len(picture) > 0 {
		if err := os.WriteFile(c.file(id, ".jpg"), picture, 0o600); err != nil {
			return err
		}
	}
	return c.change(func(s *state) error {
		v := s.Videos[id]
		if v == nil {
			return errors.New("no such video")
		}
		v.Seconds, v.Thumb = seconds, v.Thumb || len(picture) > 0
		return nil
	})
}

// open reads a video as it was before it was locked.
func (c *Channel) open(v Video) (io.ReadSeekCloser, error) {
	f, err := os.Open(c.file(v.ID, ".locked"))
	if err != nil {
		return nil, errors.New("this video can't be read right now")
	}
	return &unlocked{File: f, key: v.Key}, nil
}

type unlocked struct {
	*os.File
	key []byte
	at  int64
}

func (u *unlocked) Seek(offset int64, whence int) (int64, error) {
	at, err := u.File.Seek(offset, whence)
	if err == nil {
		u.at = at
	}
	return at, err
}

func (u *unlocked) Read(p []byte) (int, error) {
	n, err := u.File.Read(p)
	if n > 0 {
		if lockErr := Keystream(u.key, u.at, p[:n]); lockErr != nil {
			return 0, lockErr
		}
		u.at += int64(n)
	}
	return n, err
}

// WriteTo hides the file's own, which would send the locked bytes.
func (u *unlocked) WriteTo(w io.Writer) (int64, error) {
	return io.Copy(w, struct{ io.Reader }{u})
}

// piece reads one locked piece.
func (c *Channel) piece(id string, n int64) ([]byte, error) {
	if n < 0 || n > maxVideo/PieceSize {
		return nil, errors.New("no such piece")
	}
	f, err := os.Open(c.file(id, ".locked"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, PieceSize)
	got, err := f.ReadAt(buf, n*PieceSize)
	if got == 0 {
		return nil, fmt.Errorf("no such piece: %w", err)
	}
	return buf[:got], nil
}

// Price writes an amount the way people read it.
func Price(cents int64, currency string) string {
	return fmt.Sprintf("%d.%02d %s", cents/100, cents%100, strings.ToUpper(currency))
}
