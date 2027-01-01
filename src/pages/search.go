package pages

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/between"
	"github.com/bclml/yourbook/src/share"
)

// Found is an answer to a search.
type Found struct {
	ID     string    `json:"id"`
	URL    string    `json:"url"`
	Title  string    `json:"title"`
	Piece  string    `json:"piece"`
	Last   time.Time `json:"last"`
	Copy   bool      `json:"copy"`
	Saved  bool      `json:"saved"`
	Shared bool      `json:"shared"`
	Owner  string    `json:"owner,omitempty"` // a friend
	Person string    `json:"person,omitempty"`
}

// Words splits what someone types.
func Words(s string) []string {
	w := strings.Fields(strings.ToLower(s))
	return w[:min(len(w), 12)]
}

// Match scores a text: all words must be there, and titles count more.
func Match(words []string, title, text string) (score int) {
	title, text = strings.ToLower(title), strings.ToLower(text)
	for _, w := range words {
		in, n := strings.Contains(title, w), strings.Count(text, w)
		if !in && n == 0 {
			return 0
		}
		score += min(n, 5) + 1
		if in {
			score += 10
		}
	}
	return score
}

// Piece is the part of a text around the first word found.
func Piece(words []string, text string) string {
	low, at := strings.ToLower(text), -1
	for _, w := range words {
		if i := strings.Index(low, w); i >= 0 && (at < 0 || i < at) {
			at = i
		}
	}
	// Some letters change length in lower case, so the place is only near.
	start := min(max(0, at-60), len(text))
	piece := text[start:min(len(text), start+220)]
	if start > 0 {
		if _, rest, ok := strings.Cut(piece, " "); ok {
			piece = "…" + rest
		}
	}
	return strings.ToValidUTF8(piece, "")
}

func (s *Service) find(typed string, only func(Page) bool) []Found {
	words := Words(typed)
	type hit struct {
		Found
		score int
	}
	hits := []hit{}
	s.mu.Lock()
	for _, p := range s.pages {
		if !only(p) {
			continue
		}
		score := 1
		if len(words) > 0 {
			if score = Match(words, p.Title+" "+p.URL, p.Text); score == 0 {
				continue
			}
			score += 2 * len(p.Seen)
		}
		hits = append(hits, hit{Found{ID: p.ID, URL: p.URL, Title: p.Title, Piece: Piece(words, p.Text), Last: p.last(), Copy: p.Size > 0, Saved: p.Saved, Shared: p.Shared}, score})
	}
	s.mu.Unlock()
	slices.SortFunc(hits, func(a, b hit) int { return cmp.Or(b.score-a.score, b.Last.Compare(a.Last)) })
	out := []Found{}
	for _, h := range hits[:min(len(hits), maxFound)] {
		out = append(out, h.Found)
	}
	return out
}

// Find searches the person's own pages. Without words it gives the newest.
func (s *Service) Find(typed string) []Found { return s.find(typed, func(Page) bool { return true }) }

type question struct {
	Words string `json:"words"`
}

func (s *Service) serve() error {
	s.door = between.NewDoor(s.node, share.Search)
	between.On(s.door, "/find", func(_ context.Context, _ between.Who, in question) ([]Found, error) {
		if len(Words(in.Words)) == 0 || len(in.Words) > 300 {
			return []Found{}, nil
		}
		// Friends see what was offered to them, and not when or how often it
		// was read.
		found := s.find(in.Words, func(p Page) bool { return p.Shared })
		for i := range found {
			found[i].Last, found[i].Copy, found[i].Saved, found[i].Shared = time.Time{}, false, false, false
		}
		return found[:min(len(found), 20)], nil
	})
	return s.door.Open()
}

// Friends asks friends for pages they offered. They see the words.
func (s *Service) Friends(ctx context.Context, typed string) []Found {
	out := []Found{}
	between.Everyone(ctx, s.node, share.Search, "/find", question{typed}, func(who between.Who, all []Found) {
		for _, f := range all[:min(len(all), 20)] {
			if f.URL = Clean(f.URL); f.URL == "" {
				continue
			}
			f.Title, f.Piece = clip(f.Title, 300), clip(f.Piece, 300)
			f.Owner, f.Person = who.ID, who.Contact.Name()
			out = append(out, f)
		}
	})
	return out
}
