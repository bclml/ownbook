package online

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/channel"
)

// Form is what the person entered to connect a site.
type Form struct {
	Site   string `json:"site"`
	Server string `json:"server"`
	User   string `json:"user"`
	Secret string `json:"secret"`
	AppID  string `json:"appId"`
	AppKey string `json:"appKey"`
}

// waiting is a connection the person still has to allow on the site's own page.
type waiting struct {
	account  Account
	verifier string // proves that this box asked
	back     string
	until    time.Time
}

// doors are the sites' pages for allowing a program in.
var doors = map[string]struct {
	page, token, scope string
	extra              url.Values
}{
	"google":    {"https://accounts.google.com/o/oauth2/v2/auth", "https://oauth2.googleapis.com/token", "https://www.googleapis.com/auth/drive.readonly", url.Values{"access_type": {"offline"}, "prompt": {"consent"}}},
	"microsoft": {"https://login.microsoftonline.com/consumers/oauth2/v2.0/authorize", "https://login.microsoftonline.com/consumers/oauth2/v2.0/token", "Files.Read offline_access User.Read", nil},
	"dropbox":   {"https://www.dropbox.com/oauth2/authorize", "https://api.dropboxapi.com/oauth2/token", "account_info.read files.metadata.read files.content.read", url.Values{"token_access_type": {"offline"}}},
	"x":         {"https://x.com/i/oauth2/authorize", "https://api.x.com/2/oauth2/token", "tweet.read tweet.write users.read offline.access", nil},
}

// Connect starts a connection. For most sites it returns a page to open, where
// the person allows it. Back is the address that page returns to.
func (s *Service) Connect(ctx context.Context, f Form, back string) (page string, err error) {
	site, err := siteOf(f.Site)
	if err != nil {
		return "", err
	}
	if site.ByHand {
		return "", errors.New(site.Name + " doesn't let programs connect")
	}
	a := Account{ID: rand.Text(), Site: site.ID, User: strings.TrimSpace(f.User), Secret: strings.TrimSpace(f.Secret)}
	need := func(what string) bool { return slices.Contains(site.Needs, what) }
	if need("user") && a.User == "" || need("secret") && a.Secret == "" {
		return "", errors.New("fill in every box")
	}
	if need("server") {
		server := strings.TrimSpace(f.Server)
		if !strings.Contains(server, "://") {
			server = "https://" + server
		}
		if a.Server, err = channel.CleanURL(server); err != nil {
			return "", err
		}
	}
	if need("app") {
		a.App = App{strings.TrimSpace(f.AppID), strings.TrimSpace(f.AppKey)}
		if a.App.ID == "" {
			a.App = ours[site.ID]
		}
		if a.App.ID == "" {
			return "", errors.New("enter the ID of your registration with " + site.Name)
		}
	}
	switch site.ID {
	case "webdav":
		if _, err := s.listDAV(ctx, a, ""); err != nil {
			return "", err
		}
		a.Name = a.User
		return "", s.put(a)
	case "bluesky":
		in, err := s.enterBluesky(ctx, a)
		if err != nil {
			return "", err
		}
		a.Name = in.Handle
		return "", s.put(a)
	case "facebook":
		var me struct {
			Name string `json:"name"`
		}
		if err := s.ask(ctx, request{method: "GET", address: facebook + url.PathEscape(a.User) + "?fields=name", header: bearer(a.Secret)}, &me); err != nil {
			return "", err
		}
		a.Name = me.Name
		return "", s.put(a)
	case "mastodon":
		// A Mastodon server registers any program that asks, for free.
		var app struct {
			ID     string `json:"client_id"`
			Secret string `json:"client_secret"`
		}
		body, kind := asJSON(map[string]string{"client_name": "YourBook", "redirect_uris": back, "scopes": mastodonScope})
		if err := s.ask(ctx, request{method: "POST", address: a.Server + "/api/v1/apps", body: body, kind: kind}, &app); err != nil {
			return "", err
		}
		a.App = App{app.ID, app.Secret}
		return s.openDoor(a, a.Server+"/oauth/authorize", mastodonScope, nil, back), nil
	}
	door := doors[site.ID]
	return s.openDoor(a, door.page, door.scope, door.extra, back), nil
}

const mastodonScope = "read:accounts read:statuses write:statuses write:media"

func (s *Service) openDoor(a Account, page, scope string, extra url.Values, back string) string {
	state, verifier := rand.Text(), rand.Text()+rand.Text()
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"response_type": {"code"}, "client_id": {a.App.ID}, "redirect_uri": {back}, "scope": {scope}, "state": {state},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
	}
	for k, v := range extra {
		q[k] = v
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for old, w := range s.waiting {
		if time.Now().After(w.until) {
			delete(s.waiting, old)
		}
	}
	s.waiting[state] = waiting{a, verifier, back, time.Now().Add(time.Hour)}
	return page + "?" + q.Encode()
}

// Finish completes a connection with the address the site sent the person to.
func (s *Service) Finish(ctx context.Context, address string) error {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil {
		return errors.New("copy the whole address of the page you ended on")
	}
	q := u.Query()
	s.mu.Lock()
	w, ok := s.waiting[q.Get("state")]
	delete(s.waiting, q.Get("state"))
	s.mu.Unlock()
	if !ok || time.Now().After(w.until) {
		return errors.New("that address is not from this connection, or is too old; start again")
	}
	if q.Get("code") == "" {
		return errors.New("the site did not allow it")
	}
	a := w.account
	if err := s.trade(ctx, &a, tokenPage(a), url.Values{
		"grant_type": {"authorization_code"}, "code": {q.Get("code")}, "redirect_uri": {w.back}, "code_verifier": {w.verifier},
	}); err != nil {
		return err
	}
	if a.Name, err = s.nameOf(ctx, a); err != nil {
		return err
	}
	return s.put(a)
}

func tokenPage(a Account) string {
	if a.Site == "mastodon" {
		return a.Server + "/oauth/token"
	}
	return doors[a.Site].token
}

// trade gets access from a site, for a code or to renew it.
func (s *Service) trade(ctx context.Context, a *Account, address string, form url.Values) error {
	form.Set("client_id", a.App.ID)
	header := map[string]string{}
	if a.App.Secret != "" {
		if a.Site == "x" {
			header["Authorization"] = "Basic " + base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(a.App.ID)+":"+url.QueryEscape(a.App.Secret)))
		} else {
			form.Set("client_secret", a.App.Secret)
		}
	}
	var out struct {
		Access  string `json:"access_token"`
		Renew   string `json:"refresh_token"`
		Seconds int    `json:"expires_in"`
	}
	if err := s.ask(ctx, request{method: http.MethodPost, address: address, body: []byte(form.Encode()), kind: "application/x-www-form-urlencoded", header: header}, &out); err != nil {
		return err
	}
	if out.Access == "" {
		return errors.New("the site gave no access")
	}
	a.Secret, a.Expires = out.Access, time.Time{}
	if out.Seconds > 0 {
		a.Expires = time.Now().Add(time.Duration(out.Seconds) * time.Second).UTC()
	}
	if out.Renew != "" {
		a.Renew = out.Renew
	}
	return nil
}

// fresh returns an account whose access works for at least a few more minutes.
func (s *Service) fresh(ctx context.Context, id string) (Account, error) {
	// One at a time: many sites accept each renewal only once.
	s.renewing.Lock()
	defer s.renewing.Unlock()
	a, err := s.account(id)
	if err != nil || a.Renew == "" || a.Expires.IsZero() || time.Until(a.Expires) > 5*time.Minute {
		return a, err
	}
	if err := s.trade(ctx, &a, tokenPage(a), url.Values{"grant_type": {"refresh_token"}, "refresh_token": {a.Renew}}); err != nil {
		return a, err
	}
	return a, s.update(id, func(b *Account) { b.Secret, b.Renew, b.Expires = a.Secret, a.Renew, a.Expires })
}

func bearer(secret string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + secret}
}

func (s *Service) nameOf(ctx context.Context, a Account) (string, error) {
	var out struct {
		User struct {
			Email string `json:"emailAddress"`
		} `json:"user"` // Google
		Principal string `json:"userPrincipalName"` // Microsoft
		Email     string `json:"email"`             // Dropbox
		Account   string `json:"acct"`              // Mastodon
		Data      struct {
			Name string `json:"username"`
		} `json:"data"` // X
	}
	r := request{method: "GET", header: bearer(a.Secret)}
	switch a.Site {
	case "google":
		r.address = "https://www.googleapis.com/drive/v3/about?fields=user(emailAddress)"
	case "microsoft":
		r.address = "https://graph.microsoft.com/v1.0/me"
	case "dropbox":
		r.method, r.address = "POST", "https://api.dropboxapi.com/2/users/get_current_account"
	case "mastodon":
		r.address = a.Server + "/api/v1/accounts/verify_credentials"
	case "x":
		r.address = "https://api.x.com/2/users/me"
	}
	if err := s.ask(ctx, r, &out); err != nil {
		return "", err
	}
	for _, name := range []string{out.User.Email, out.Principal, out.Email, out.Account, out.Data.Name} {
		if name != "" {
			return name, nil
		}
	}
	return a.Site, nil
}
