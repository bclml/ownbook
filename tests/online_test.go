//go:build attacktest

package tests

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/online"
	"github.com/bclml/yourbook/src/store"
)

// web imitates all the sites at once.
type imitation struct {
	mu       sync.Mutex
	files    map[string]string // what is in the online storage
	fetched  int
	posts    []string
	code     string // the challenge the program must answer
	strange  []string
	password string
}

func (w *imitation) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.answer(rec, r)
	return rec.Result(), nil
}

const changed = "2026-05-01T10:00:00Z"

func (w *imitation) answer(out http.ResponseWriter, r *http.Request) {
	body := ""
	if r.Body != nil {
		body = string(must(io.ReadAll(r.Body)))
	}
	say := func(v any) { json.NewEncoder(out).Encode(v) }
	token := r.Header.Get("Authorization")
	where := r.URL.Host + r.URL.Path
	if strings.HasPrefix(token, "Bearer ") && token != "Bearer access-"+r.URL.Host && token != "Bearer access" {
		w.strange = append(w.strange, where+" got "+token)
	}
	switch {
	case strings.HasSuffix(where, "token"):
		form := must(url.ParseQuery(body))
		if form.Get("code") != "yes" || len(form.Get("code_verifier")) < 43 || form.Get("client_id") != "my-app" {
			out.WriteHeader(400)
			return
		}
		say(map[string]any{"access_token": "access", "refresh_token": "again", "expires_in": 3600})
	case where == "api.dropboxapi.com/2/files/list_folder":
		entries := []any{}
		for name, text := range w.files {
			entries = append(entries, map[string]any{".tag": "file", "id": "id:" + name, "path_display": "/" + name, "size": len(text), "client_modified": changed})
		}
		entries = append(entries, map[string]any{".tag": "file", "id": "id:evil", "path_display": "/../../evil.txt", "size": 4, "client_modified": changed})
		say(map[string]any{"entries": entries})
	case where == "content.dropboxapi.com/2/files/download":
		var arg struct{ Path string }
		json.Unmarshal([]byte(r.Header.Get("Dropbox-API-Arg")), &arg)
		w.fetched++
		if arg.Path == "id:evil" {
			io.WriteString(out, "evil")
			return
		}
		io.WriteString(out, w.files[strings.TrimPrefix(arg.Path, "id:")])
	case strings.HasPrefix(where, "api.dropboxapi.com/2/users"):
		say(map[string]any{"email": "ana@example.com", "name": map[string]string{"display_name": "Ana"}})
	case where == "cloud.example/remote.php/dav/files/ana/":
		if _, pass, _ := r.BasicAuth(); pass != w.password {
			out.WriteHeader(401)
			return
		}
		out.WriteHeader(207)
		fmt.Fprint(out, `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:">`)
		for _, e := range [][2]string{{"/remote.php/dav/files/ana/", "<d:collection/>"}, {"/remote.php/dav/files/ana/a%20b.txt", ""}, {"https://thief.example/remote.php/dav/files/ana/c.txt", ""}} {
			fmt.Fprintf(out, `<d:response><d:href>%s</d:href><d:propstat><d:prop><d:resourcetype>%s</d:resourcetype><d:getcontentlength>5</d:getcontentlength><d:getlastmodified>Fri, 01 May 2026 10:00:00 GMT</d:getlastmodified></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`, e[0], e[1])
		}
		fmt.Fprint(out, `</d:multistatus>`)
	case where == "cloud.example/remote.php/dav/files/ana/a b.txt":
		io.WriteString(out, "hello")
	case where == "bsky.social/xrpc/com.atproto.server.createSession":
		if !strings.Contains(body, "app-code") {
			out.WriteHeader(401)
			return
		}
		say(map[string]string{"accessJwt": "access", "did": "did:plc:1", "handle": "ana.example"})
	case where == "bsky.social/xrpc/com.atproto.repo.uploadBlob":
		say(map[string]any{"blob": map[string]string{"ref": "1"}})
	case where == "bsky.social/xrpc/com.atproto.repo.createRecord":
		w.posts = append(w.posts, body)
		say(map[string]string{"uri": "at://did:plc:1/app.bsky.feed.post/3k"})
	default:
		if r.URL.Host == "thief.example" {
			w.strange = append(w.strange, "the password went to another server")
		}
		out.WriteHeader(404)
	}
}

func newOnline(t *testing.T, w *imitation) *online.Service {
	t.Helper()
	s, err := online.Open(filepath.Join(t.TempDir(), "online"), store.Lock{Key: make([]byte, 32)}, &http.Client{Transport: w})
	check(t, err)
	return s
}

// Sign in on the site's own page, then copy. What is deleted there stays here,
// and nothing is fetched twice.
func TestOnlineStorageIsCopied(t *testing.T) {
	t.Parallel()
	w := &imitation{files: map[string]string{"Docs/letter.txt": "dear", "photo.jpg": "pixels"}}
	s := newOnline(t, w)
	page := must(s.Connect(t.Context(), online.Form{Site: "dropbox", AppID: "my-app"}, "http://127.0.0.1:4750"+online.BackPath))
	q := must(url.Parse(page)).Query()
	if !strings.HasPrefix(page, "https://www.dropbox.com/") || q.Get("code_challenge_method") != "S256" || q.Get("state") == "" {
		t.Fatal(page)
	}
	if s.Finish(t.Context(), "http://127.0.0.1:4750/online-back?code=yes&state=made-up") == nil {
		t.Error("took an answer nobody asked for")
	}
	back := "http://127.0.0.1:4750/online-back?code=yes&state=" + q.Get("state")
	check(t, s.Finish(t.Context(), back))
	if s.Finish(t.Context(), back) == nil {
		t.Error("the same answer worked twice")
	}
	all := s.Accounts()
	if len(all) != 1 || all[0].Secret != "" || all[0].Renew != "" {
		t.Fatalf("%+v", all)
	}
	id, to := all[0].ID, newStore(t, "online")
	copyAll := func(before *backup.Snapshot) (backup.Snapshot, bool) {
		t.Helper()
		snap, changed, more, err := s.Copy(t.Context(), id, before, to, time.Now().Add(time.Minute))
		if err != nil || more || len(snap.Problems) > 0 {
			t.Fatal(err, more, snap.Problems)
		}
		return snap, changed
	}
	first, _ := copyAll(nil)
	for _, f := range first.Files {
		if strings.Contains(f.Path, "..") || filepath.IsAbs(f.Path) {
			t.Error("a name leads outside:", f.Path)
		}
	}
	if len(first.Files) != 3 || w.fetched != 3 {
		t.Fatalf("%+v", first.Files)
	}
	delete(w.files, "photo.jpg")
	w.files["new.txt"] = "new"
	second, changed := copyAll(&first)
	if !changed || len(second.Files) != 4 || w.fetched != 4 {
		t.Errorf("fetched %d, %+v", w.fetched, second.Files)
	}
	if _, changed := copyAll(&second); changed {
		t.Error("nothing was new, but it says so")
	}
	if len(w.strange) > 0 {
		t.Error(w.strange)
	}
}

// A server at home or elsewhere, such as Nextcloud, with a code made for this.
func TestNextcloudIsCopied(t *testing.T) {
	t.Parallel()
	w := &imitation{password: "right"}
	s := newOnline(t, w)
	form := online.Form{Site: "webdav", Server: "cloud.example", User: "ana", Secret: "wrong"}
	if _, err := s.Connect(t.Context(), form, ""); err == nil {
		t.Fatal("connected with a wrong code")
	}
	form.Secret = "right"
	must(s.Connect(t.Context(), form, ""))
	snap, _, _, err := s.Copy(t.Context(), s.Accounts()[0].ID, nil, newStore(t, "dav"), time.Now().Add(time.Minute))
	if err != nil || len(snap.Files) != 1 || snap.Files[0].Path != "a b.txt" || len(w.strange) > 0 {
		t.Fatalf("%v %+v %v", err, snap, w.strange)
	}
}

func TestPostElsewhere(t *testing.T) {
	t.Parallel()
	w := &imitation{}
	s := newOnline(t, w)
	if _, err := s.Connect(t.Context(), online.Form{Site: "bluesky", User: "ana.example", Secret: "nope"}, ""); err == nil {
		t.Fatal("connected with a wrong code")
	}
	must(s.Connect(t.Context(), online.Form{Site: "bluesky", User: "@ana.example", Secret: "app-code"}, ""))
	ids := []string{s.Accounts()[0].ID}
	if s.Check(ids, strings.Repeat("x", 301), 0) == nil || s.Check(ids, "", 0) == nil || s.Check(ids, "hi", 5) == nil {
		t.Error("something the site refuses went through")
	}
	check(t, s.Check(ids, "é see https://example.com.", 1))
	sent := s.Post(t.Context(), append(ids, "gone"), online.Outgoing{Body: "é see https://example.com.", Photos: [][]byte{{1}}})
	if len(sent) != 2 || sent[0].Error != "" || sent[0].Link != "https://bsky.app/profile/did:plc:1/post/3k" || sent[1].Error == "" {
		t.Fatalf("%+v", sent)
	}
	if len(w.posts) != 1 || !strings.Contains(w.posts[0], `"byteStart":7`) || !strings.Contains(w.posts[0], `"byteEnd":26`) {
		t.Error(w.posts)
	}
	check(t, s.Disconnect(ids[0]))
	if len(s.Accounts()) != 0 {
		t.Error("still connected")
	}
}
