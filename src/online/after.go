package online

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"io/fs"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// After posting, people can see here how it went on the other site, and change
// or delete it there where the site lets programs do that.

const (
	madeLabel = "ownbook posts elsewhere"
	maxMade   = 2000
	maxShown  = 50 // comments
)

// Made is a post on another site.
type Made struct {
	Post    string `json:"post"` // the same post here
	Account string `json:"account"`
	Site    string `json:"site"`
	Ref     string `json:"ref"` // the site's own name for it
	Link    string `json:"link"`
}

// Comment is an answer on another site.
type Comment struct {
	Name string `json:"name"`
	Body string `json:"body"`
}

// Seen is how a post is doing on another site now.
type Seen struct {
	Account  string    `json:"account"`
	Site     string    `json:"site"`
	Link     string    `json:"link"`
	Counts   bool      `json:"counts"` // the site tells
	Likes    int       `json:"likes"`
	Shares   int       `json:"shares"`
	Replies  int       `json:"replies"`
	Comments []Comment `json:"comments"`
	Edits    bool      `json:"edits"` // can be changed from here
	Problem  string    `json:"problem,omitempty"`
}

func (s *Service) madePath() string { return s.path + ".posts" }

// made reads the list. The caller holds mu.
func (s *Service) made() (out []Made, err error) {
	data, err := s.lock.Read(s.madePath(), madeLabel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &out)
	}
	return out, err
}

func (s *Service) saveMade(list []Made) error {
	data, err := json.Marshal(list[max(0, len(list)-maxMade):])
	if err != nil {
		return err
	}
	return s.lock.Write(s.madePath(), madeLabel, data)
}

// Remember notes where a post went.
func (s *Service) Remember(post string, sent []Sent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.made()
	if err != nil {
		return err
	}
	for _, o := range sent {
		if o.Error == "" && o.ref != "" {
			list = append(list, Made{Post: post, Account: o.Account, Site: o.Site, Ref: o.ref, Link: o.Link})
		}
	}
	return s.saveMade(list)
}

// Elsewhere lists this person's posts that are also on other sites.
func (s *Service) Elsewhere() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.made()
	out := []string{}
	for _, m := range list {
		if !slices.Contains(out, m.Post) {
			out = append(out, m.Post)
		}
	}
	return out, err
}

func (s *Service) of(post, account string) ([]Made, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.made()
	return slices.DeleteFunc(list, func(m Made) bool { return m.Post != post || account != "" && m.Account != account }), err
}

// Look asks each site how a post is doing.
func (s *Service) Look(ctx context.Context, post string) ([]Seen, error) {
	list, err := s.of(post, "")
	if err != nil {
		return nil, err
	}
	out := []Seen{}
	for _, m := range list {
		seen := Seen{Account: m.Account, Site: m.Site, Link: m.Link, Comments: []Comment{}, Edits: m.Site == "mastodon" || m.Site == "facebook"}
		a, err := s.fresh(ctx, m.Account)
		if err == nil {
			err = s.look(ctx, a, m, &seen)
		}
		if err != nil {
			seen.Problem = err.Error()
		}
		if len(seen.Comments) > maxShown {
			seen.Comments = seen.Comments[:maxShown]
		}
		out = append(out, seen)
	}
	return out, nil
}

func (s *Service) look(ctx context.Context, a Account, m Made, seen *Seen) error {
	switch m.Site {
	case "mastodon":
		at := a.Server + "/api/v1/statuses/" + url.PathEscape(m.Ref)
		var status struct {
			Likes   int `json:"favourites_count"`
			Shares  int `json:"reblogs_count"`
			Replies int `json:"replies_count"`
		}
		if err := s.ask(ctx, request{method: "GET", address: at, header: bearer(a.Secret)}, &status); err != nil {
			return err
		}
		seen.Counts, seen.Likes, seen.Shares, seen.Replies = true, status.Likes, status.Shares, status.Replies
		var under struct {
			Descendants []struct {
				Content string `json:"content"`
				Account struct {
					Name string `json:"acct"`
				} `json:"account"`
			} `json:"descendants"`
		}
		if err := s.ask(ctx, request{method: "GET", address: at + "/context", header: bearer(a.Secret)}, &under); err != nil {
			return err
		}
		for _, d := range under.Descendants {
			seen.Comments = append(seen.Comments, Comment{d.Account.Name, plainText(d.Content)})
		}
	case "bluesky":
		in, err := s.enterBluesky(ctx, a)
		if err != nil {
			return err
		}
		type post struct {
			Likes   int `json:"likeCount"`
			Shares  int `json:"repostCount"`
			Replies int `json:"replyCount"`
			Author  struct {
				Handle string `json:"handle"`
			} `json:"author"`
			Record struct {
				Text string `json:"text"`
			} `json:"record"`
		}
		var answer struct {
			Thread struct {
				Post    post `json:"post"`
				Replies []struct {
					Post post `json:"post"`
				} `json:"replies"`
			} `json:"thread"`
		}
		if err := s.ask(ctx, request{method: "GET", address: bluesky + "app.bsky.feed.getPostThread?" + url.Values{"uri": {m.Ref}, "depth": {"1"}}.Encode(), header: bearer(in.Access)}, &answer); err != nil {
			return err
		}
		p := answer.Thread.Post
		seen.Counts, seen.Likes, seen.Shares, seen.Replies = true, p.Likes, p.Shares, p.Replies
		for _, r := range answer.Thread.Replies {
			seen.Comments = append(seen.Comments, Comment{r.Post.Author.Handle, r.Post.Record.Text})
		}
	case "facebook":
		type total struct {
			Summary struct {
				Count int `json:"total_count"`
			} `json:"summary"`
		}
		var post struct {
			Likes    total `json:"likes"`
			Comments struct {
				total
				Data []struct {
					Message string `json:"message"`
					From    struct {
						Name string `json:"name"`
					} `json:"from"`
				} `json:"data"`
			} `json:"comments"`
		}
		if err := s.ask(ctx, request{method: "GET", address: facebook + url.PathEscape(m.Ref) + "?" + url.Values{"fields": {"likes.summary(true),comments.summary(true){message,from}"}}.Encode(), header: bearer(a.Secret)}, &post); err != nil {
			return err
		}
		seen.Counts, seen.Likes, seen.Replies = true, post.Likes.Summary.Count, post.Comments.Summary.Count
		for _, c := range post.Comments.Data {
			seen.Comments = append(seen.Comments, Comment{c.From.Name, c.Message})
		}
	}
	return nil // X charges for every look
}

// Change gives a post on another site new words.
func (s *Service) Change(ctx context.Context, post, account, body string) error {
	if err := s.Check([]string{account}, body, 0); err != nil {
		return err
	}
	return s.each(ctx, post, account, func(a Account, m Made) error {
		switch m.Site {
		case "mastodon":
			at := a.Server + "/api/v1/statuses/" + url.PathEscape(m.Ref)
			var now struct {
				Media []struct {
					ID string `json:"id"`
				} `json:"media_attachments"`
			}
			if err := s.ask(ctx, request{method: "GET", address: at, header: bearer(a.Secret)}, &now); err != nil {
				return err
			}
			ids := []string{} // or the photos would be dropped
			for _, p := range now.Media {
				ids = append(ids, p.ID)
			}
			data, kind := asJSON(map[string]any{"status": body, "media_ids": ids})
			return s.ask(ctx, request{method: "PUT", address: at, body: data, kind: kind, header: bearer(a.Secret)}, &struct{}{})
		case "facebook":
			data, kind := asJSON(map[string]string{"message": body})
			return s.ask(ctx, request{method: "POST", address: facebook + url.PathEscape(m.Ref), body: data, kind: kind, header: bearer(a.Secret)}, &struct{}{})
		}
		return errors.New("that site doesn't let programs change a post; delete it and post again")
	})
}

// Delete takes a post away on one other site.
func (s *Service) Delete(ctx context.Context, post, account string) error {
	if account == "" {
		return errors.New("choose a site")
	}
	if err := s.each(ctx, post, account, func(a Account, m Made) error { return s.remove(ctx, a, m) }); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.made()
	if err != nil {
		return err
	}
	return s.saveMade(slices.DeleteFunc(list, func(m Made) bool { return m.Post == post && m.Account == account }))
}

func (s *Service) remove(ctx context.Context, a Account, m Made) error {
	r := request{method: "DELETE", header: bearer(a.Secret)}
	switch m.Site {
	case "mastodon":
		r.address = a.Server + "/api/v1/statuses/" + url.PathEscape(m.Ref)
	case "facebook":
		r.address = facebook + url.PathEscape(m.Ref)
	case "x":
		r.address = "https://api.x.com/2/tweets/" + url.PathEscape(m.Ref)
	case "bluesky":
		in, err := s.enterBluesky(ctx, a)
		if err != nil {
			return err
		}
		r.method, r.address, r.header = "POST", bluesky+"com.atproto.repo.deleteRecord", bearer(in.Access)
		r.body, r.kind = asJSON(map[string]string{"repo": in.ID, "collection": "app.bsky.feed.post", "rkey": m.Ref[strings.LastIndex(m.Ref, "/")+1:]})
	default:
		return errors.New("unknown site")
	}
	return s.ask(ctx, r, &struct{}{})
}

func (s *Service) each(ctx context.Context, post, account string, do func(Account, Made) error) error {
	list, err := s.of(post, account)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return errors.New("that post is not on this site")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	a, err := s.fresh(ctx, account)
	if err != nil {
		return err
	}
	for _, m := range list {
		if err := do(a, m); err != nil {
			return err
		}
	}
	return nil
}

var tags = regexp.MustCompile(`<[^>]*>`)

// plainText keeps only the words. The page shows them as text anyway.
func plainText(s string) string {
	s = strings.NewReplacer("</p><p>", "\n", "<br>", "\n", "<br />", "\n").Replace(s)
	return strings.TrimSpace(html.UnescapeString(tags.ReplaceAllString(s, "")))
}
