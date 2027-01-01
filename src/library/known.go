package library

import (
	"cmp"
	"slices"
	"strings"

	"github.com/bclml/yourbook/src/media"
)

// Fact is what the box found out by reading an item: the words in a document,
// or what a photo looks like. Learning it takes time, so it is done once.
type Fact struct {
	Words string      `json:"words,omitempty"`
	Look  *media.Look `json:"look,omitempty"`
	Song  *media.Song `json:"song,omitempty"`
	Read  bool        `json:"read,omitempty"` // looked for text in the picture
}

// Version is another copy of the same photo, such as a smaller one that came
// from a social media site.
type Version struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Size   int64    `json:"size"`
	From   []string `json:"from"`
	Width  int      `json:"width"`
	Height int      `json:"height"`
}

const maxCompared = 400 // pictures that share a key, before giving up on it

// stack puts photos that look alike together, with the best one on top. The
// others can still be opened, and every file stays where it is.
func (l *Library) stack(known map[string]Fact) {
	type group struct {
		look media.Look
		all  []*Item
	}
	byKey := map[uint32][]*group{}
	var groups []*group
	for _, i := range l.items {
		look := known[i.ID].Look
		if i.Kind != media.Photo || look == nil || look.Plain() {
			continue
		}
		var mine *group
		keys := look.Keys()
		for _, k := range keys {
			for _, g := range byKey[k] {
				if mine == nil && g.look.Alike(*look) {
					mine = g
				}
			}
		}
		if mine != nil {
			mine.all = append(mine.all, i)
			continue
		}
		mine = &group{*look, []*Item{i}}
		groups = append(groups, mine)
		for _, k := range keys {
			if len(byKey[k]) < maxCompared {
				byKey[k] = append(byKey[k], mine)
			}
		}
	}
	under := map[*Item]bool{}
	for _, g := range groups {
		if len(g.all) < 2 {
			continue
		}
		pixels := func(i *Item) int { return known[i.ID].Look.Width * known[i.ID].Look.Height }
		slices.SortStableFunc(g.all, func(a, b *Item) int {
			return cmp.Or(cmp.Compare(pixels(b), pixels(a)), cmp.Compare(b.Size, a.Size))
		})
		top := g.all[0]
		for _, o := range g.all[1:] {
			under[o] = true
			look := known[o.ID].Look
			top.Versions = append(top.Versions, Version{o.ID, o.Name, o.Size, slices.Clone(o.From), look.Width, look.Height})
			top.learnFrom(o)
		}
	}
	l.items = slices.DeleteFunc(l.items, func(i *Item) bool { return under[i] })
}

// learnFrom keeps the best of what another copy knew.
func (i *Item) learnFrom(o *Item) {
	if o.exact && !i.exact || o.exact == i.exact && o.Date.Before(i.Date) {
		i.Date, i.exact = o.Date, o.exact
	}
	i.Description = cmp.Or(i.Description, o.Description)
	if i.Latitude == 0 && i.Longitude == 0 {
		i.Latitude, i.Longitude = o.Latitude, o.Longitude
	}
	for _, a := range o.Albums {
		if !slices.Contains(i.Albums, a) {
			i.Albums = append(i.Albums, a)
		}
	}
	for _, f := range o.From {
		if !slices.Contains(i.From, f) {
			i.From = append(i.From, f)
		}
	}
}

// Unknown lists what can still be learned, newest first.
func (l *Library) Unknown(known map[string]Fact) []*Item {
	out := []*Item{}
	for _, i := range l.items {
		if _, ok := known[i.ID]; !ok && (i.Kind == media.Photo || i.Kind == media.Document || i.Kind == media.Music) {
			out = append(out, i)
		}
	}
	return out
}

// Videos lists every video, newest first.
func (l *Library) Videos() []*Item {
	return slices.DeleteFunc(slices.Clone(l.items), func(i *Item) bool { return i.Kind != media.Video })
}

// Unread lists pictures and documents nobody has looked for text in, newest
// first. Documents whose text is already known aren't among them.
func (l *Library) Unread(known map[string]Fact) []*Item {
	out := []*Item{}
	for _, i := range l.items {
		f, ok := known[i.ID]
		pdf := i.Kind == media.Document && strings.HasSuffix(strings.ToLower(i.Name), ".pdf")
		if ok && !f.Read && f.Words == "" && (i.Kind == media.Photo || pdf) {
			out = append(out, i)
		}
	}
	return out
}
