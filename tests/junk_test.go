//go:build attacktest

package tests

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bclml/yourbook/src/talk"
)

// careful are actions that do something outside the test, or sign out.
var careful = []string{"startup-set", "window", "window-always", "window-default", "window-mine", "window-open", "server-find", "server-shares", "server-signin", "smart", "smart-do", "router", "maps-fetch", "signout", "link", "unlink", "awake-set", "person-leave", "setup", "delete"}

// Whatever arrives, the box answers with words, and goes on working.
func TestNonsenseToEveryAction(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	c := startComputer(t, filepath.Join(dir, "main"), freePort(t))
	check(t, c.do("setup", map[string]string{"name": "Ana", "store": filepath.Join(dir, "ana"), "password": "ana's password"}, nil))
	actions, fields := map[string]bool{}, map[string]bool{}
	action, field := regexp.MustCompile(`(?:act|handle)\((?:s, )?mux, "([a-z/-]+)"`), regexp.MustCompile(`json:"([a-zA-Z]+)`)
	onAir := strings.Fields("name hello say block join drop seen")
	files := append(must(filepath.Glob("../src/web/*.go")), must(filepath.Glob("../src/*/*.go"))...)
	for _, f := range files {
		text := string(must(os.ReadFile(f)))
		if strings.Contains(filepath.ToSlash(f), "/web/") {
			for _, m := range action.FindAllStringSubmatch(text, -1) {
				if strings.HasSuffix(m[1], "-") { // one of several, see nodeActions
					for _, n := range onAir {
						actions[m[1]+n] = true
					}
					continue
				}
				actions[m[1]] = !slices.Contains(careful, m[1])
			}
			for _, m := range field.FindAllStringSubmatch(text, -1) {
				fields[m[1]] = true
			}
		}
	}
	if len(actions) < 150 || len(fields) < 80 {
		t.Fatal(len(actions), len(fields))
	}
	values := []string{`"x"`, `"../../x"`, `""`, `-1`, `9000000000000`, `true`, `["x"]`, `[]`, `[{}]`, `{}`, `{"x":"y"}`, `{"x":true}`, `null`}
	work := make(chan string)
	var wait sync.WaitGroup
	for range 8 {
		wait.Go(func() {
			for name := range work {
				bodies := []string{`{}`, `null`, `[]`, `"x"`, `{`, ``}
				for f := range fields {
					for _, v := range values {
						bodies = append(bodies, fmt.Sprintf(`{%q:%s}`, f, v))
					}
				}
				for _, body := range bodies {
					r := httptest.NewRequest("POST", c.base+"/api/"+name, strings.NewReader(body))
					r.Header.Set("Content-Type", "application/json")
					for _, k := range c.http.Jar.Cookies(r.URL) {
						r.AddCookie(k)
					}
					w := httptest.NewRecorder()
					c.page.ServeHTTP(w, r)
					if text := w.Body.Bytes(); w.Code >= 500 || w.Code != 200 && !json.Valid(text) && w.Code != http.StatusForbidden || w.Code == http.StatusUnauthorized {
						t.Errorf("%s %s: %d %.200s", name, body, w.Code, text)
						break
					}
				}
			}
		})
	}
	for name, fine := range actions {
		if fine {
			work <- name
		}
	}
	close(work)
	wait.Wait()
	until(t, "the box, which started again for home-only", func() bool { p, code := c.look(t); return code == 200 && p.Ready })
}

func TestStoriesPollsAndReplies(t *testing.T) {
	t.Parallel()
	ann, _ := newBox(t, "Ann")
	ben, _ := newBox(t, "Ben")
	cat, _ := newBox(t, "Cat")
	defer ann.Close()
	defer ben.Close()
	defer cat.Close()
	makeFriends(t, ann, ben)
	makeFriends(t, ann, cat)
	p := must(ann.Talk().PublishAllowed("Where to?", nil, nil, "", talk.Extra{Poll: []string{"Sea", "Hills"}, Story: true}))
	sees := func(who interface{ Feed() []talk.Post }) bool { l := who.Feed(); return len(l) == 1 && l[0].ID == p.ID }
	until(t, "the story", func() bool { ben.Wake(); cat.Wake(); return sees(ben.Talk()) && sees(cat.Talk()) })
	if u := ben.Talk().Feed()[0].Until; u == nil {
		t.Error("the story never ends")
	}
	me := boxID(ann)
	if ben.Talk().Vote(me, p.ID, 7) == nil {
		t.Error("voted for something that isn't there")
	}
	check(t, ben.Talk().Vote(me, p.ID, 0))
	check(t, ben.Talk().Vote(me, p.ID, 1)) // changed their mind
	check(t, ben.Talk().Like(me, p.ID, true))
	check(t, ben.Talk().Reply(me, p.ID, "I vote hills"))
	find := func(all []talk.Reaction, body string) (n int) {
		for _, r := range all {
			if !r.Removed && r.Body == body {
				n++
			}
		}
		return n
	}
	until(t, "Ben's answer at Ann's", func() bool { ben.Wake(); return find(ann.Talk().Reactions(), "I vote hills") == 1 })
	until(t, "Ben's answer at Cat's", func() bool { cat.Wake(); return find(cat.Talk().Reactions(), "I vote hills") == 1 })
	votes := 0
	for _, r := range ann.Talk().Reactions() {
		if strings.HasPrefix(r.ID, "vote") && !r.Removed {
			votes++
		}
	}
	if votes != 1 {
		t.Errorf("%d votes from one person: %+v", votes, ann.Talk().Reactions())
	}
	check(t, ann.Talk().Retract(p.ID))
	until(t, "the post to go", func() bool { ben.Wake(); return len(ben.Talk().Feed()) == 0 })
}
