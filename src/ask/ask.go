// Package ask understands short requests, typed or spoken: switch a light, find
// something, open a room, or ask whether all is well. It follows strict rules
// instead of guessing, so it also works on a small computer, and never does
// something nobody said. The answers are text. Nothing is switched, sent or
// called before the person confirms it with a tap.
package ask

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/bclml/yourbook/src/smart"
)

// Answer is what the page shows.
type Answer struct {
	Heard string     `json:"heard"`
	Say   string     `json:"say"`
	Do    []smart.Do `json:"do,omitempty"`    // after a tap
	Find  string     `json:"find,omitempty"`  // words to search for
	Room  string     `json:"room,omitempty"`  // of the page
	Call  string     `json:"call,omitempty"`  // a friend, after a tap
	Dial  string     `json:"dial,omitempty"`  // a phone number, after a tap
	Write string     `json:"write,omitempty"` // a friend, after a tap
	Text  string     `json:"text,omitempty"`  // what to write
	Add   string     `json:"add,omitempty"`   // to the shopping list, after a tap
	State bool       `json:"state,omitempty"` // tell how backup and drives are
	Guess bool       `json:"guess,omitempty"` // a language model said it, so it can be wrong

	Unsure bool `json:"-"` // the rules didn't really understand, see Think
}

// Friend is someone who can be called.
type Friend struct{ ID, Name string }

// World is what someone may talk about.
type World struct {
	Things  []smart.Thing
	Scenes  []smart.Scene
	Friends []Friend
}

// Words are in English and French, because speech is turned into either.
var (
	on     = regexp.MustCompile(`\b(turn|switch|put) on\b|\bturn .+ on$|\bswitch .+ on$|\b(allume[rz]?|ouvre la lumiere)\b`)
	off    = regexp.MustCompile(`\b(turn|switch|shut) off\b|\b(turn|switch|shut) .+ off$|\b(etein[sdt][a-z]*|ferme la lumiere)\b`)
	dim    = regexp.MustCompile(`\b(dim|brighten|set|mets?|baisse[rz]?|monte[rz]?)\b`)
	level  = regexp.MustCompile(`\b(\d{1,3}) ?(%|percent|per cent|pour ?cent)`)
	every  = regexp.MustCompile(`\b(everything|all( the)? (lights?|things?)|tout(es?)?( les lumieres)?)\b`)
	find   = regexp.MustCompile(`^(?:please )?(?:find|search(?: for)?|look for|look up|where (?:is|are|did i put)|when (?:is|was|did i)|what(?:'s| is| was)|show me|how much (?:is|was|did)|cherche[rz]?|trouve[rz]?|ou (?:est|sont)|quand)\s+(.+)$`)
	call   = regexp.MustCompile(`^(?:please )?(?:call|phone|ring|appelle[rz]?)\s+(.+)$`)
	write  = regexp.MustCompile(`^(?:please )?(?:text|message|tell|write(?: to)?|ecri[st]? a|dis a)\s+(.+)$`)
	add    = regexp.MustCompile(`^(?:please )?(?:add|put|ajoute[rz]?)\s+(.+?)\s+(?:to|on|a)\s+(?:the |my |la )?(?:shopping |grocery )?(?:list|liste(?: d'epicerie)?)$`)
	health = regexp.MustCompile(`\b(backups?|drives?|disks?|hard drive|sauvegardes?|disques?)\b.*\b(ok|okay|fine|good|working|healthy|safe|status|doing|bon|correct)\b|\b(is|are|how).*\b(backups?|drives?|disks?)\b|\bis everything (ok|okay|fine|alright)\b|\btout va bien\b`)
	open   = regexp.MustCompile(`^(?:open|go to|show|ouvre[rz]?|montre[rz]?)\s+(?:the |my |me |les |la |le )*(.+)$`)
	number = regexp.MustCompile(`^\+?\d{3,20}$`)
	little = regexp.MustCompile(`\b(the|my|a|an|some|please|in|of|for|to|le|la|les|mon|ma|mes|un|une|des|du|de|dans|s'il (vous|te) plait)\b`)
)

var rooms = map[string][]string{
	"news": {"feed", "posts", "news", "fil"}, "library": {"library", "photos", "pictures", "videos", "files", "bibliotheque"}, "chat": {"chat", "chats", "messages"},
	"groups": {"groups", "groupes"}, "letters": {"mail", "email", "courriel"}, "watch": {"watch", "channels"}, "music": {"music", "musique", "playlists"}, "desk": {"documents", "notes"},
	"shop": {"shop", "orders", "boutique"}, "find": {"search", "recherche"}, "maps": {"map", "maps", "carte"}, "friends": {"friends", "amis"}, "safe": {"backup", "sauvegarde"},
	"gear": {"hardware", "materiel"}, "house": {"settings", "reglages"},
}

// Accents are left out while comparing.
var folded = map[rune]rune{'é': 'e', 'è': 'e', 'ê': 'e', 'ë': 'e', 'à': 'a', 'â': 'a', 'ä': 'a', 'î': 'i', 'ï': 'i', 'ô': 'o', 'ö': 'o', 'ù': 'u', 'û': 'u', 'ü': 'u', 'ç': 'c'}

// asSaid gives words back with the accents they had.
func asSaid(heard string, chosen []string) string {
	out := []string{}
	for _, w := range strings.FieldsFunc(strings.ToLower(heard), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if slices.Contains(chosen, plain(w)) {
			out = append(out, w)
		}
	}
	return strings.Join(out, " ")
}

func plain(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(".,!?;:\"“”«»", r) {
			return ' '
		}
		if r == '’' {
			return '\''
		}
		if f, ok := folded[r]; ok {
			return f
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func words(s string) []string {
	return strings.FieldsFunc(little.ReplaceAllString(plain(s), " "), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// same forgives an S at the end.
func same(a, b string) bool { return strings.TrimSuffix(a, "s") == strings.TrimSuffix(b, "s") }

// meant finds the names that were said. Every word of a name must be there,
// except for words that only say what kind of thing it is.
func meant[T any](said []string, all []T, name func(T) string) []T {
	kinds := []string{"light", "lamp", "plug", "switch", "lumiere", "lampe", "prise"}
	type hit struct {
		of T
		n  int
	}
	hits, best := []hit{}, 0
	for _, t := range all {
		n, ok := 0, true
		for _, w := range words(name(t)) {
			if slices.ContainsFunc(said, func(s string) bool { return same(s, w) }) {
				n++
			} else if !slices.ContainsFunc(kinds, func(k string) bool { return same(k, w) }) {
				ok = false
			}
		}
		// "Lamp" alone names nothing in particular.
		if ok && n > 0 {
			hits, best = append(hits, hit{t, n}), max(best, n)
		}
	}
	out := []T{}
	for _, h := range hits {
		if h.n == best {
			out = append(out, h.of)
		}
	}
	return out
}

// Understand works out what was asked.
func Understand(heard string, w World) Answer {
	if r := []rune(heard); len(r) > 500 {
		heard = string(r[:500])
	}
	a, s := Answer{Heard: strings.TrimSpace(heard)}, plain(heard)
	said := words(s)
	things := slices.DeleteFunc(slices.Clone(w.Things), func(t smart.Thing) bool { return t.Hidden })
	nameOf := func(t smart.Thing) string { return t.Name }
	if m := add.FindStringSubmatch(s); m != nil {
		a.Add, a.Say = m[1], "Add “"+m[1]+"” to your shopping list?"
		return a
	}
	percent := 0
	if m := level.FindStringSubmatch(s); m != nil {
		percent, _ = strconv.Atoi(m[1])
		percent = min(percent, 100)
	}
	if turnOff, turnOn := off.MatchString(s), on.MatchString(s); turnOff || turnOn || percent > 0 && dim.MatchString(s) {
		a.Unsure = turnOff && turnOn // "turn this on and that off" is too much for rules
		chosen := meant(said, things, nameOf)
		if len(chosen) == 0 && every.MatchString(s) {
			chosen = things
		}
		if len(chosen) == 0 {
			if scenes := meant(said, w.Scenes, func(s smart.Scene) string { return s.Name }); len(scenes) == 1 && !turnOff {
				a.Do, a.Say = scenes[0].Do, "Start “"+scenes[0].Name+"”?"
				return a
			}
			a.Unsure = true
			a.Say = "No light or plug at home has that name. You can see and rename them under Hardware."
			return a
		}
		names := []string{}
		for _, t := range chosen {
			a.Do = append(a.Do, smart.Do{ID: t.ID, On: !turnOff && !(percent == 0 && level.MatchString(s)), Bright: percent})
			names = append(names, t.Name)
		}
		a.Say = map[bool]string{true: "Turn on ", false: "Turn off "}[a.Do[0].On] + list(names)
		if percent > 0 {
			a.Say = "Set " + list(names) + " to " + strconv.Itoa(percent) + "%"
		}
		a.Say += "?"
		return a
	}
	if scenes := meant(said, w.Scenes, func(s smart.Scene) string { return s.Name }); len(scenes) == 1 && len(words(scenes[0].Name)) == len(said) {
		a.Do, a.Say = scenes[0].Do, "Start “"+scenes[0].Name+"”?"
		return a
	}
	if m := call.FindStringSubmatch(s); m != nil {
		if f, ok := who(m[1], w.Friends); ok {
			a.Call, a.Say = f.ID, "Call "+f.Name+"?"
		} else {
			a.Say, a.Unsure = "No friend, or more than one, has that name.", true
			if digits := strings.NewReplacer(" ", "", "-", "", "(", "", ")", "").Replace(m[1]); number.MatchString(digits) {
				a.Dial, a.Say, a.Unsure = digits, "Call "+m[1]+"?", false
			}
		}
		return a
	}
	if m := write.FindStringSubmatch(s); m != nil {
		if f, ok := who(m[1], w.Friends); ok {
			a.Write, a.Text = f.ID, after(heard, f.Name)
			a.Say = "Write this to " + f.Name + "?"
			return a
		}
	}
	if health.MatchString(s) {
		a.State, a.Say = true, "This is how it stands."
		return a
	}
	if m := open.FindStringSubmatch(s); m != nil {
		for room, names := range rooms {
			if slices.Contains(names, m[1]) {
				a.Room, a.Say = room, "Here it is."
				return a
			}
		}
		a.Find, a.Say = asSaid(heard, words(m[1])), "This is what you have about it."
		return a
	}
	a.Find, a.Say = asSaid(heard, said), "This is what you have about it."
	if m := find.FindStringSubmatch(s); m != nil {
		a.Find = asSaid(heard, words(m[1]))
	} else if len(strings.Fields(s)) > 3 {
		a.Unsure = true // a few words alone are a search, and a sentence is not
	}
	if a.Find == "" {
		a.Say = "Say for example “turn off the kitchen light”, “find the furnace filter size”, or “call Sam”."
	}
	return a
}

// who finds the one friend that a sentence starts with.
func who(s string, all []Friend) (Friend, bool) {
	found, longest := []Friend{}, 0
	for _, f := range all {
		name := plain(f.Name)
		first, _, _ := strings.Cut(name, " ")
		for _, n := range []string{name, first} {
			if n != "" && (s == n || strings.HasPrefix(s, n+" ") || strings.HasPrefix(s, n+"'")) {
				if len(n) > longest {
					found, longest = nil, len(n)
				}
				if len(n) == longest && !slices.Contains(found, f) {
					found = append(found, f)
				}
			}
		}
	}
	return cmp.Or(append(found, Friend{})[0]), len(found) == 1
}

// after gives the message itself: what was said after the name.
func after(heard, name string) string {
	first, _, _ := strings.Cut(name, " ")
	for _, n := range []string{name, first} {
		if i := strings.Index(strings.ToLower(heard), strings.ToLower(n)); i >= 0 && i+len(n) <= len(heard) {
			rest := strings.TrimLeft(heard[i+len(n):], " ,:;-")
			for _, lead := range []string{"that ", "que "} {
				rest = strings.TrimPrefix(rest, lead)
			}
			return rest
		}
	}
	return ""
}

func list(names []string) string {
	if len(names) > 6 {
		return strconv.Itoa(len(names)) + " things"
	}
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
