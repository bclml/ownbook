package box

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/pages"
	"github.com/bclml/yourbook/src/talk"
)

// Pages are the web pages this person read and saved.
func (b *Box) Pages() *pages.Service { return b.pages }

// Hit is something of this person's own that was found.
type Hit struct {
	Kind   string    `json:"kind"` // paper, post, message, mail, group, listing
	ID     string    `json:"id"`
	Title  string    `json:"title"`
	Piece  string    `json:"piece"`
	Time   time.Time `json:"time"`
	People []string  `json:"people,omitempty"` // in the chat
}

const maxHits = 60

// Find searches documents, posts, messages and mail. Files and web pages have
// searches of their own.
func (b *Box) Find(typed string) []Hit {
	words := pages.Words(typed)
	type scored struct {
		Hit
		score int
	}
	all := []scored{}
	if len(words) == 0 {
		return []Hit{}
	}
	try := func(h Hit, text string) {
		if n := pages.Match(words, h.Title, text); n > 0 {
			h.Piece = pages.Piece(words, text)
			all = append(all, scored{h, n})
		}
	}
	for _, p := range b.desk.All() {
		try(Hit{Kind: "paper", ID: p.ID, Title: p.Title, Time: p.Changed}, textIn(p.Body))
	}
	for _, p := range b.talk.Feed() {
		try(Hit{Kind: "post", ID: p.ID, Time: p.Time, People: []string{string(p.Author)}}, p.Body)
	}
	for kind, name := range map[talk.Kind]string{talk.Chat: "message", talk.Mail: "mail"} {
		for _, m := range b.talk.Messages(kind) {
			people := []string{string(m.From)}
			for _, p := range m.To {
				people = append(people, string(p))
			}
			try(Hit{Kind: name, ID: m.ID, Title: m.Subject, Time: m.Sent, People: people}, m.Body)
		}
	}
	for _, l := range b.shop.Look().Listings {
		try(Hit{Kind: "listing", ID: l.ID, Title: l.Title}, l.Text)
	}
	slices.SortStableFunc(all, func(a, b scored) int { return cmp.Or(b.score-a.score, b.Time.Compare(a.Time)) })
	out := []Hit{}
	for _, h := range all[:min(len(all), maxHits)] {
		out = append(out, h.Hit)
	}
	return out
}

// textIn collects everything readable in a document.
func textIn(body json.RawMessage) string {
	var all any
	if json.Unmarshal(body, &all) != nil {
		return ""
	}
	var out strings.Builder
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			if !strings.HasPrefix(v, "data:") {
				out.WriteString(v)
				out.WriteByte(' ')
			}
		case []any:
			for _, x := range v {
				walk(x)
			}
		case map[string]any:
			for _, x := range v {
				walk(x)
			}
		}
	}
	walk(all)
	return out.String()
}
