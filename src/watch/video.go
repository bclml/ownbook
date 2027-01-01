package watch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/channel"
	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/share"
	"github.com/bclml/yourbook/src/store"
	"github.com/bclml/yourbook/src/talk"
)

// video is one being watched.
type video struct {
	s    *Service
	from Followed
	info channel.Shown
	list string
	sums []string
	size int64
	key  []byte

	mu      sync.Mutex
	used    time.Time
	friends []identity.Contact // who have pieces
	turn    int
	helped  int64                   // bytes from friends since last asked
	getting map[int64]chan struct{} // pieces on their way
}

func (v *video) lastUsed() time.Time {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.used
}

// reach says how to talk to a channel.
func (s *Service) reach(f Followed) (*http.Client, string, error) {
	id, ok := strings.CutPrefix(f.Address, friendsOwn)
	if !ok {
		return channel.Outward(), f.Address, nil
	}
	c, err := s.friend(talk.PersonID(id))
	if err != nil {
		return nil, "", err
	}
	return s.client(c, 30*time.Second), "http://box/channel", nil
}

func (s *Service) friend(id talk.PersonID) (identity.Contact, error) {
	for _, c := range s.node.Friends() {
		if fp, err := c.Fingerprint(); err == nil && talk.PersonID(fp) == id {
			return c, nil
		}
	}
	return identity.Contact{}, errors.New("you are not friends")
}

func (s *Service) client(c identity.Contact, patience time.Duration) *http.Client {
	return &http.Client{Timeout: patience, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return s.node.Dial(ctx, c.DeviceAddress(1), share.Watch)
	}}}
}

// ask talks to a channel as this viewer.
func (s *Service) ask(ctx context.Context, client *http.Client, f Followed, method, address string, in, out any) error {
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
	req.Header.Set("Authorization", "Bearer "+f.Secret)
	res, err := client.Do(req)
	if err != nil {
		return errors.New("that channel can't be reached right now")
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		var problem struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &problem) != nil || problem.Error == "" {
			problem.Error = "the channel answered " + res.Status
		}
		return errors.New(problem.Error)
	}
	return json.Unmarshal(data, out)
}

// Tell passes an action from the page to a channel, such as using a gift code.
func (s *Service) Tell(ctx context.Context, channelID, path string, in, out any) error {
	f, err := s.followed(channelID)
	if err != nil {
		return err
	}
	client, base, err := s.reach(f)
	if err != nil {
		return err
	}
	method := http.MethodPost
	if in == nil {
		method = http.MethodGet
	}
	return s.ask(ctx, client, f, method, base+path, in, out)
}

// Page is the channel's own page for this viewer, for paying. The secret is in
// the part of the address that browsers don't send.
func (s *Service) Page(channelID, videoID string) (string, error) {
	f, err := s.followed(channelID)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(f.Address, friendsOwn) {
		return "", errors.New("ask your friend for a code")
	}
	extra := url.Values{"viewer": {f.Secret}}
	if videoID != "" {
		extra.Set("v", videoID)
	}
	return f.Address + "/#" + extra.Encode(), nil
}

// start gets a video ready: its signed list of pieces, and its key.
func (s *Service) start(ctx context.Context, channelID, videoID string) (*video, error) {
	s.mu.Lock()
	if v := s.open[channelID+videoID]; v != nil {
		s.mu.Unlock()
		v.mu.Lock()
		defer v.mu.Unlock()
		v.used = time.Now()
		return v, nil
	}
	s.mu.Unlock()
	f, err := s.followed(channelID)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(f.Listing.Videos, func(v channel.Shown) bool { return v.ID == videoID })
	if i < 0 {
		return nil, errors.New("that video is no longer there")
	}
	v := &video{s: s, from: f, info: f.Listing.Videos[i], getting: map[int64]chan struct{}{}, used: time.Now()}
	v.list = v.info.List
	if v.info.Spread == channel.SpreadNever || !validName(v.list) {
		return nil, errDirect
	}
	v.friends = s.whoHas(ctx, v.list)
	if err := v.getList(ctx); err != nil {
		return nil, err
	}
	if err := v.getKey(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if other := s.open[channelID+videoID]; other != nil {
		return other, nil
	}
	if s.s.Copies[v.list] == nil {
		c := &Copy{Channel: channelID, Video: videoID, Title: v.info.Title, List: v.list}
		c.Until = s.until(s.s.Settings.Keep, channelID, videoID)
		s.s.Copies[v.list] = c
	}
	c := s.s.Copies[v.list]
	c.Used = time.Now().UTC()
	if v.info.Spread == channel.SpreadFree {
		c.Key = v.key
	}
	s.open[channelID+videoID] = v
	return v, s.save()
}

// errDirect means the creator wants the video sent only from the channel.
var errDirect = errors.New("only from the channel")

// whoHas asks all friends side by side whether they have pieces.
func (s *Service) whoHas(ctx context.Context, list string) []identity.Contact {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	out := []identity.Contact{}
	for _, c := range s.node.Friends() {
		// Another box would have to carry it, and video is too much to ask.
		if s.node.Relayed(c.DeviceAddress(1)) {
			continue
		}
		wg.Go(func() {
			if _, err := get(ctx, s.client(c, 3*time.Second), "http://box/have?list="+list, "", 16); err == nil {
				mu.Lock()
				defer mu.Unlock()
				out = append(out, c)
			}
		})
	}
	wg.Wait()
	return out
}

func get(ctx context.Context, client *http.Client, address, secret string, most int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("answered %s", res.Status)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, most+1))
	if err == nil && int64(len(data)) > most {
		err = errors.New("too much")
	}
	return data, err
}

const maxList = 16 << 20

// getList finds the signed list of pieces, here, at a friend's, or at the
// channel. Its name is the hash of its content, and the listing that holds that
// name is signed too.
func (v *video) getList(ctx context.Context) error {
	path := filepath.Join(v.s.folder(v.list), "list")
	use := func(data []byte) error {
		var signed channel.Signed
		if err := json.Unmarshal(data, &signed); err != nil {
			return err
		}
		var p channel.Pieces
		if channel.ListSum(signed) != v.list {
			return errors.New("another list")
		}
		if err := channel.Check(v.from.ID, "pieces", signed, &p); err != nil {
			return err
		}
		if p.Video != v.info.ID || p.Size <= 0 || int64(len(p.Sums)) != (p.Size+channel.PieceSize-1)/channel.PieceSize {
			return errors.New("the list is damaged")
		}
		v.sums, v.size = p.Sums, p.Size
		return nil
	}
	if data, err := os.ReadFile(path); err == nil && use(data) == nil {
		return nil
	}
	keep := func(data []byte) error {
		if err := use(data); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		return store.Replace(path, data)
	}
	for _, c := range v.friends {
		if data, err := get(ctx, v.s.client(c, 20*time.Second), "http://box/list?list="+v.list, "", maxList); err == nil && keep(data) == nil {
			return nil
		}
	}
	client, base, err := v.s.reach(v.from)
	if err != nil {
		return err
	}
	data, err := get(ctx, client, base+"/api/pieces?id="+url.QueryEscape(v.info.ID), v.from.Secret, maxList)
	if err != nil {
		return errors.New("that channel can't be reached right now")
	}
	return keep(data)
}

// getKey gets what unlocks the video. Only the channel gives it, unless the
// video is free to spread: then a copy here may have it, and so may friends.
func (v *video) getKey(ctx context.Context) error {
	v.s.mu.Lock()
	if c := v.s.s.Copies[v.list]; c != nil && v.info.Spread == channel.SpreadFree {
		v.key = c.Key
	}
	v.s.mu.Unlock()
	if len(v.key) == 32 {
		return nil
	}
	var out struct {
		Key []byte `json:"key"`
	}
	client, base, err := v.s.reach(v.from)
	if err == nil {
		err = v.s.ask(ctx, client, v.from, http.MethodGet, base+"/api/key?id="+url.QueryEscape(v.info.ID), nil, &out)
	}
	if err != nil && v.info.Spread == channel.SpreadFree {
		for _, c := range v.friends {
			// A wrong key only gives a video that doesn't play.
			if key, askErr := get(ctx, v.s.client(c, 10*time.Second), "http://box/key?list="+v.list, "", 32); askErr == nil && len(key) == 32 {
				v.key = key
				return nil
			}
		}
	}
	if err != nil {
		return err
	}
	if len(out.Key) != 32 {
		return errors.New("the channel gave no key")
	}
	v.key = out.Key
	return nil
}

// piece returns one locked piece, which is checked.
func (v *video) piece(ctx context.Context, n int64) ([]byte, error) {
	if n < 0 || n >= int64(len(v.sums)) {
		return nil, io.EOF
	}
	path := filepath.Join(v.s.folder(v.list), strconv.FormatInt(n, 10))
	for {
		if data, err := os.ReadFile(path); err == nil && v.right(n, data) {
			return data, nil
		}
		v.mu.Lock()
		v.used = time.Now()
		wait := v.getting[n]
		if wait == nil {
			break // and keep mu
		}
		v.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	ready := make(chan struct{})
	v.getting[n] = ready
	v.mu.Unlock()
	defer func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		delete(v.getting, n)
		close(ready)
	}()
	data, err := v.fetch(ctx, n)
	if err != nil {
		return nil, err
	}
	if err := store.Replace(path, data); err != nil {
		return data, nil // it can still be watched without a copy
	}
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	if c := v.s.s.Copies[v.list]; c != nil {
		c.Bytes += int64(len(data))
		c.Used = time.Now().UTC()
	}
	return data, nil
}

func (v *video) right(n int64, data []byte) bool {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) == v.sums[n]
}

// fetch takes turns between friends, and falls back on the channel.
func (v *video) fetch(ctx context.Context, n int64) ([]byte, error) {
	v.mu.Lock()
	friends := slices.Clone(v.friends)
	v.turn++
	turn := v.turn
	v.mu.Unlock()
	for i := range min(len(friends), 3) {
		c := friends[(turn+i)%len(friends)]
		// Slower than this can't keep up with a video.
		data, err := get(ctx, v.s.client(c, 8*time.Second), fmt.Sprintf("http://box/piece?list=%s&n=%d", v.list, n), "", channel.PieceSize)
		if err == nil && v.right(n, data) {
			v.mu.Lock()
			v.helped += int64(len(data))
			v.mu.Unlock()
			return data, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	client, base, err := v.s.reach(v.from)
	if err != nil {
		return nil, err
	}
	data, err := get(ctx, client, fmt.Sprintf("%s/api/piece?id=%s&n=%d", base, url.QueryEscape(v.info.ID), n), v.from.Secret, channel.PieceSize)
	if err != nil {
		return nil, errors.New("the video can't be fetched right now")
	}
	if !v.right(n, data) {
		return nil, errors.New("a piece of the video is damaged")
	}
	return data, nil
}
