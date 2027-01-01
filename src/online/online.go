// Package online connects one person's YourBook to their accounts elsewhere. It
// copies files from online storage into their backup, and posts to other social
// sites when they choose to.
//
// It only uses each site's official way in, and never asks for the password of
// a site. Access is kept in the person's locked section, goes only to that
// site, and ends when they disconnect.
//
// There are two kinds of sites. Some let anyone in with a code that the person
// makes in their settings there. Others only talk to programs that a developer
// registered. YourBook has no company behind it, so for those the person enters
// the ID of their own registration, unless the project has one (see ours).
package online

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/store"
)

const (
	label     = "ownbook online accounts"
	maxAnswer = 32 << 20
	// BackPath is the page a site sends people back to.
	BackPath = "/online-back"
)

// Account is a connection to one site.
type Account struct {
	ID   string `json:"id"`
	Site string `json:"site"`
	Name string `json:"name"` // as the site shows it
	// Server is the site's address, for sites that anyone can run.
	Server  string    `json:"server,omitempty"`
	User    string    `json:"user,omitempty"`
	Secret  string    `json:"secret,omitempty"` // access, or a code made for programs
	Renew   string    `json:"renew,omitempty"`
	Expires time.Time `json:"expires,omitzero"`
	App     App       `json:"app,omitzero"`
	// Copied is when everything was last copied, and Problem what went wrong.
	Copied  time.Time `json:"copied,omitzero"`
	Files   int       `json:"files,omitempty"`
	Problem string    `json:"problem,omitempty"`
}

// App is a registration with a site.
type App struct {
	ID     string `json:"id"`
	Secret string `json:"secret,omitempty"`
}

// Site is what the page needs to know about a kind of account.
type Site struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Files bool   `json:"files"` // can be copied from
	Posts bool   `json:"posts"` // can be posted to
	// Needs says what to ask for: "server", "user", "secret", "app".
	Needs []string `json:"needs"`
	Help  string   `json:"help"`
	Limit int      `json:"limit,omitempty"` // characters in a post
	// Ready means that the project is registered, so people only sign in.
	Ready bool `json:"ready,omitempty"`
	// Photos is how many go in one post.
	Photos int `json:"photos,omitempty"`
	// ByHand means that programs can't connect. Help says what people can do.
	ByHand bool `json:"byHand,omitempty"`
}

var sites = []Site{
	{ID: "google", Name: "Google Drive", Files: true, Needs: []string{"app"}, Help: "In Google's developer console, turn on the Drive API and make an OAuth client of the type Desktop app. Google asks you to connect again every 7 days while that registration is in testing."},
	{ID: "microsoft", Name: "OneDrive", Files: true, Needs: []string{"app"}, Help: "Register an app in Microsoft Entra, for personal accounts, with the platform Mobile and desktop."},
	{ID: "dropbox", Name: "Dropbox", Files: true, Needs: []string{"app"}, Help: "Make an app in the Dropbox App Console, with permission to read file content."},
	{ID: "webdav", Name: "Nextcloud or other WebDAV", Files: true, Needs: []string{"server", "user", "secret"}, Help: "In Nextcloud's security settings, make an app password. Don't use your normal password."},
	{ID: "mastodon", Name: "Mastodon", Posts: true, Needs: []string{"server"}, Help: "Enter your server, such as mastodon.social.", Limit: 500, Photos: 4},
	{ID: "bluesky", Name: "Bluesky", Posts: true, Needs: []string{"user", "secret"}, Help: "In Bluesky's settings, make an app password. Don't use your normal password.", Limit: 300, Photos: 4},
	{ID: "facebook", Name: "Facebook Page", Posts: true, Needs: []string{"user", "secret"}, Help: "Enter your Page's ID, and a Page access token from Facebook's developer tools. Facebook doesn't let programs post to personal profiles.", Limit: 5000, Photos: 1},
	// Reddit lets no new programs in since October 2026, and ended its feeds in
	// November. So people post on its own page, filled in by phone.js, and bring
	// in the copy of their data that it gives them (package archive).
	{ID: "reddit", Name: "Reddit", ByHand: true, Needs: []string{}, Help: "Reddit doesn't let programs like YourBook in, so there is nothing to connect. To post there, write your post in your feed and choose Reddit under it. To get your posts, comments and saved posts, ask Reddit for your data, and bring in the zip file above."},
	{ID: "x", Name: "X", Posts: true, Needs: []string{"app"}, Help: "Register an app in X's developer portal. X charges you for each post.", Limit: 280},
}

// ours holds registrations made by the project. A site in this list needs
// nothing but a normal sign-in on its own page, by anyone who uses YourBook.
// There are none yet. Only public client IDs belong here, never a secret.
var ours = map[string]App{}

// Sites lists what can be connected.
func Sites() []Site {
	out := slices.Clone(sites)
	for i := range out {
		out[i].Ready = ours[out[i].ID].ID != ""
	}
	return out
}

func siteOf(id string) (Site, error) {
	for _, s := range sites {
		if s.ID == id {
			return s, nil
		}
	}
	return Site{}, errors.New("unknown site")
}

// Service holds one person's accounts.
type Service struct {
	path   string
	lock   store.Lock
	client *http.Client

	renewing sync.Mutex
	mu       sync.Mutex
	s        []Account
	waiting  map[string]waiting // connections under way, by state
}

// Open loads a person's accounts.
func Open(path string, lock store.Lock, client *http.Client) (*Service, error) {
	s := &Service{path: path, lock: lock, client: client, waiting: map[string]waiting{}}
	data, err := lock.Read(path, label)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &s.s)
	}
	if err != nil {
		return nil, fmt.Errorf("online accounts: %w", err)
	}
	return s, nil
}

// Accounts lists connections, without what gives access.
func (s *Service) Accounts() []Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Account{}
	for _, a := range s.s {
		a.Secret, a.Renew, a.App = "", "", App{}
		out = append(out, a)
	}
	return out
}

func (s *Service) account(id string) (Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.s {
		if a.ID == id {
			return a, nil
		}
	}
	return Account{}, errors.New("that account is no longer connected")
}

// put saves an account. A second connection to the same one replaces the first.
func (s *Service) put(a Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := slices.DeleteFunc(slices.Clone(s.s), func(b Account) bool {
		return b.ID == a.ID || b.Site == a.Site && b.Server == a.Server && b.Name == a.Name
	})
	return s.save(append(next, a))
}

// update changes an account unless it was disconnected meanwhile.
func (s *Service) update(id string, edit func(*Account)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := slices.Clone(s.s)
	for i := range next {
		if next[i].ID == id {
			edit(&next[i])
			return s.save(next)
		}
	}
	return errors.New("that account is no longer connected")
}

func (s *Service) save(next []Account) error {
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := s.lock.Write(s.path, label, data); err != nil {
		return err
	}
	s.s = next
	return nil
}

// Disconnect forgets an account. What was copied stays.
func (s *Service) Disconnect(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.save(slices.DeleteFunc(slices.Clone(s.s), func(a Account) bool { return a.ID == id }))
}

// request is one question to a site.
type request struct {
	method, address string
	header          map[string]string
	body            []byte
	kind            string // of the body
}

func asJSON(v any) ([]byte, string) {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err) // only plain values are sent
	}
	return data, "application/json"
}

// send makes a request and returns the open answer, or the site's own words
// about what is wrong.
func (s *Service) send(ctx context.Context, r request) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, r.method, r.address, bytes.NewReader(r.body))
	if err != nil {
		return nil, err
	}
	if r.kind != "" {
		req.Header.Set("Content-Type", r.kind)
	}
	for k, v := range r.header {
		req.Header.Set(k, v)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s can't be reached right now", req.URL.Host)
	}
	if res.StatusCode/100 == 2 {
		return res, nil
	}
	defer res.Body.Close()
	text, _ := io.ReadAll(io.LimitReader(res.Body, 2<<10))
	return nil, &refusal{res.StatusCode, req.URL.Host, strings.ToValidUTF8(string(text), "")}
}

type refusal struct {
	status     int
	host, text string
}

func (r *refusal) Error() string {
	if r.status == http.StatusUnauthorized {
		return r.host + " no longer accepts this connection; connect it again"
	}
	return fmt.Sprintf("%s answered %d: %s", r.host, r.status, r.text)
}

// ask is send for small JSON answers.
func (s *Service) ask(ctx context.Context, r request, out any) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	res, err := s.send(ctx, r)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if err := json.NewDecoder(io.LimitReader(res.Body, maxAnswer)).Decode(out); err != nil {
		return errors.New("the site's answer was not understood")
	}
	return nil
}
