package online

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime/multipart"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const facebook = "https://graph.facebook.com/v24.0/"

// Outgoing is a post for other sites. Photos are small copies without the place
// they were taken.
type Outgoing struct {
	Body   string
	Photos [][]byte
}

// Sent is how it went at one site.
type Sent struct {
	Account string `json:"account"`
	Site    string `json:"site"`
	Link    string `json:"link,omitempty"`
	Error   string `json:"error,omitempty"`
	ref     string // the site's own name for it, see after.go
}

// Post sends a post to the chosen accounts. One that fails doesn't stop others.
func (s *Service) Post(ctx context.Context, ids []string, out Outgoing) []Sent {
	sent := []Sent{}
	for _, id := range ids {
		one := Sent{Account: id}
		a, err := s.fresh(ctx, id)
		if err == nil {
			one.Site = a.Site
			one.Link, one.ref, err = s.post(ctx, a, out)
		}
		if err != nil {
			one.Error = err.Error()
		}
		sent = append(sent, one)
	}
	return sent
}

// Check finds what a site would refuse, before anything is posted.
func (s *Service) Check(ids []string, body string, photos int) error {
	for _, id := range ids {
		a, err := s.account(id)
		if err != nil {
			return err
		}
		site, err := siteOf(a.Site)
		if err != nil {
			return err
		}
		if !site.Posts {
			return fmt.Errorf("%s doesn't take posts", site.Name)
		}
		if n := utf8.RuneCountInString(body); n > site.Limit {
			return fmt.Errorf("%s takes up to %d characters, and this has %d", site.Name, site.Limit, n)
		}
		if photos > site.Photos {
			return fmt.Errorf("%s takes up to %d photos here", site.Name, site.Photos)
		}
		if body == "" && photos == 0 {
			return errors.New("write something first")
		}
	}
	return nil
}

func (s *Service) post(ctx context.Context, a Account, out Outgoing) (link, ref string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	switch a.Site {
	case "mastodon":
		return s.postMastodon(ctx, a, out)
	case "bluesky":
		return s.postBluesky(ctx, a, out)
	case "facebook":
		return s.postFacebook(ctx, a, out)
	case "x":
		var made struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		body, kind := asJSON(map[string]string{"text": out.Body})
		if err := s.ask(ctx, request{method: "POST", address: "https://api.x.com/2/tweets", body: body, kind: kind, header: bearer(a.Secret)}, &made); err != nil {
			return "", "", err
		}
		return "https://x.com/i/status/" + url.PathEscape(made.Data.ID), made.Data.ID, nil
	}
	return "", "", errors.New("that site doesn't take posts")
}

func photoForm(field string, photo []byte, extra map[string]string) ([]byte, string, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for k, v := range extra {
		if err := w.WriteField(k, v); err != nil {
			return nil, "", err
		}
	}
	part, err := w.CreateFormFile(field, "photo.jpg")
	if err == nil {
		_, err = part.Write(photo)
	}
	// Closing writes the end of the form, so it comes before taking the bytes.
	err = errors.Join(err, w.Close())
	return body.Bytes(), w.FormDataContentType(), err
}

func (s *Service) postMastodon(ctx context.Context, a Account, out Outgoing) (link, ref string, err error) {
	ids := []string{}
	for _, p := range out.Photos {
		body, kind, err := photoForm("file", p, nil)
		if err != nil {
			return "", "", err
		}
		var media struct {
			ID string `json:"id"`
		}
		if err := s.ask(ctx, request{method: "POST", address: a.Server + "/api/v2/media", body: body, kind: kind, header: bearer(a.Secret)}, &media); err != nil {
			return "", "", err
		}
		ids = append(ids, media.ID)
	}
	var made struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	body, kind := asJSON(map[string]any{"status": out.Body, "media_ids": ids})
	// The server may still be working on the photos.
	for try := range 5 {
		err = s.ask(ctx, request{method: "POST", address: a.Server + "/api/v1/statuses", body: body, kind: kind, header: bearer(a.Secret)}, &made)
		var no *refusal
		if err == nil || len(ids) == 0 || !errors.As(err, &no) || no.status != 422 {
			break
		}
		select {
		case <-time.After(time.Duration(try+1) * 2 * time.Second):
		case <-ctx.Done():
			return "", "", ctx.Err()
		}
	}
	return webOnly(made.URL), made.ID, err
}

type blueskySession struct {
	Access string `json:"accessJwt"`
	ID     string `json:"did"`
	Handle string `json:"handle"`
}

const bluesky = "https://bsky.social/xrpc/"

func (s *Service) enterBluesky(ctx context.Context, a Account) (in blueskySession, err error) {
	body, kind := asJSON(map[string]string{"identifier": strings.TrimPrefix(a.User, "@"), "password": a.Secret})
	err = s.ask(ctx, request{method: "POST", address: bluesky + "com.atproto.server.createSession", body: body, kind: kind}, &in)
	return in, err
}

func (s *Service) postBluesky(ctx context.Context, a Account, out Outgoing) (link, ref string, err error) {
	in, err := s.enterBluesky(ctx, a)
	if err != nil {
		return "", "", err
	}
	record := map[string]any{"$type": "app.bsky.feed.post", "text": out.Body, "createdAt": time.Now().UTC().Format(time.RFC3339)}
	if links := blueskyLinks(out.Body); len(links) > 0 {
		record["facets"] = links
	}
	pictures := []any{}
	for _, p := range out.Photos {
		var up struct {
			Blob any `json:"blob"`
		}
		if err := s.ask(ctx, request{method: "POST", address: bluesky + "com.atproto.repo.uploadBlob", body: p, kind: "image/jpeg", header: bearer(in.Access)}, &up); err != nil {
			return "", "", err
		}
		pictures = append(pictures, map[string]any{"alt": "", "image": up.Blob})
	}
	if len(pictures) > 0 {
		record["embed"] = map[string]any{"$type": "app.bsky.embed.images", "images": pictures}
	}
	var made struct {
		URI string `json:"uri"`
	}
	body, kind := asJSON(map[string]any{"repo": in.ID, "collection": "app.bsky.feed.post", "record": record})
	if err := s.ask(ctx, request{method: "POST", address: bluesky + "com.atproto.repo.createRecord", body: body, kind: kind, header: bearer(in.Access)}, &made); err != nil {
		return "", "", err
	}
	return "https://bsky.app/profile/" + url.PathEscape(in.ID) + "/post/" + url.PathEscape(made.URI[strings.LastIndex(made.URI, "/")+1:]), made.URI, nil
}

// blueskyLinks marks web addresses, which Bluesky doesn't find by itself. It
// counts in bytes.
func blueskyLinks(text string) []any {
	out := []any{}
	for at := 0; ; {
		i := strings.Index(text[at:], "https://")
		if i < 0 {
			return out
		}
		start := at + i
		end := start + len(text[start:])
		if n := strings.IndexAny(text[start:], " \n\t\r"); n >= 0 {
			end = start + n
		}
		for end > start && strings.ContainsRune(".,;:!?)", rune(text[end-1])) {
			end--
		}
		out = append(out, map[string]any{
			"index":    map[string]int{"byteStart": start, "byteEnd": end},
			"features": []any{map[string]string{"$type": "app.bsky.richtext.facet#link", "uri": text[start:end]}},
		})
		at = max(end, start+1)
	}
}

func (s *Service) postFacebook(ctx context.Context, a Account, out Outgoing) (link, ref string, err error) {
	page := facebook + url.PathEscape(a.User)
	r := request{method: "POST", address: page + "/feed", header: bearer(a.Secret)}
	if len(out.Photos) > 0 {
		r.address = page + "/photos"
		if r.body, r.kind, err = photoForm("source", out.Photos[0], map[string]string{"message": out.Body}); err != nil {
			return "", "", err
		}
	} else {
		r.body, r.kind = asJSON(map[string]string{"message": out.Body})
	}
	var made struct {
		ID   string `json:"id"`
		Post string `json:"post_id"`
	}
	if err := s.ask(ctx, r, &made); err != nil {
		return "", "", err
	}
	if made.Post != "" {
		made.ID = made.Post
	}
	return "https://www.facebook.com/" + url.PathEscape(made.ID), made.ID, nil
}

// webOnly keeps a site from returning an address that does something else.
func webOnly(address string) string {
	if strings.HasPrefix(address, "https://") {
		return address
	}
	return ""
}
