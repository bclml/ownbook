package hardware

import (
	_ "embed"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// The list ships with YourBook, so it works without internet and nobody learns
// what someone looked up. Computers that aren't on it are judged by the name of
// their processor, or by three questions.

//go:embed catalog.txt
var catalogText string

// Row is one line of an answer.
type Row struct {
	OK  bool   `json:"ok"`
	Can string `json:"can"`
	Why string `json:"why,omitempty"`
}

// Answer is what a computer or part is good for.
type Answer struct {
	Name string `json:"name"`
	Use  string `json:"use"` // the best use, in a sentence
	Pace Pace   `json:"pace,omitempty"`
	Tier int    `json:"tier"` // -1 for parts
	Rows []Row  `json:"rows"`
	Note string `json:"note,omitempty"`
}

type entry struct {
	names []string
	kind  string
	known map[string]string
	note  string
}

var catalog = readCatalog()

func readCatalog() (out []entry) {
	for line := range strings.Lines(catalogText) {
		part := strings.Split(strings.TrimSpace(line), ";")
		if strings.HasPrefix(line, "#") || len(part) != 4 {
			continue
		}
		e := entry{kind: strings.TrimSpace(part[1]), note: strings.TrimSpace(part[3]), known: map[string]string{}}
		for _, n := range strings.Split(part[0], "|") {
			e.names = append(e.names, strings.TrimSpace(n))
		}
		for _, f := range strings.Fields(part[2]) {
			key, value, _ := strings.Cut(f, "=")
			e.known[key] = value
		}
		out = append(out, e)
	}
	return out
}

// plain makes names comparable: "DXP-4800 Pro" is "dxp4800pro".
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '+' {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// Find looks for computers and parts by name, best first.
func Find(words string) []Answer {
	want := plain(words)
	if len(want) < 2 || len(words) > 200 {
		return []Answer{}
	}
	type hit struct {
		Answer
		score int
	}
	var hits []hit
	for _, e := range catalog {
		best, name := 0, ""
		for _, n := range e.names {
			have, score := plain(n), 0
			switch {
			case have == want:
				score = 1000
			case strings.Contains(have, want):
				score = 500 - len(have)
			case len(have) > 3 && strings.Contains(want, have):
				score = 400 + len(have)
			default:
				score = 1
				for _, w := range strings.Fields(strings.ToLower(words)) {
					if w = plain(w); w == "" || !strings.Contains(have, w) {
						score = 0
						break
					}
				}
			}
			if score > best {
				best, name = score, n
			}
		}
		if best > 0 {
			hits = append(hits, hit{e.answer(name), best})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return b.score - a.score })
	out := []Answer{}
	for _, h := range hits[:min(len(hits), 8)] {
		out = append(out, h.Answer)
	}
	if len(out) == 0 {
		if a, ok := byPart(words); ok {
			out = append(out, a)
		}
	}
	return out
}

func (e entry) number(key string) float64 { n, _ := strconv.ParseFloat(e.known[key], 64); return n }

func (e entry) answer(name string) Answer {
	a := Answer{Name: name, Note: e.note, Tier: -1, Rows: []Row{}}
	add := func(ok bool, can, why string) { a.Rows = append(a.Rows, Row{ok, can, why}) }
	switch e.kind {
	case "pc", "nas":
		mem := e.number("mem")
		if mem == 0 {
			mem = 8
		}
		a = computer(name, 64, mem, int(e.number("bays")), e.known["video"] == "yes")
		a.Note = e.note
		if e.kind == "nas" {
			a.Tier = 3
			a.Use = "A box that is always on. The YourBook system can replace its own."
		}
		if e.known["screen"] == "no" {
			a.Rows = append(a.Rows, Row{false, "Shows what it does on a screen", "It has no screen connector, so starting from a USB stick is hard to follow"})
		}
		if n := e.known["m2"]; n != "" {
			a.Rows = append(a.Rows, Row{true, "Has room for M.2 drives", n})
		}
	case "arm":
		a.Tier, a.Pace, a.Use = 1, Standard, "A small box that is always on. YourBook runs on it as a program."
		if e.number("mem") < 3 {
			a.Pace = Light
		}
		add(true, "Runs YourBook", "As a program on Raspberry Pi OS")
		add(false, "Starts the YourBook system", "That needs an Intel or AMD processor")
		add(true, "Backs up and shares with friends", "")
		add(false, "Converts videos quickly", "")
		add(false, "Holds 3.5\" drives inside", "Connect a USB drive")
	case "mac":
		a.Tier, a.Pace, a.Use = 2, Full, "A good box while it is on."
		add(true, "Runs YourBook", "As a program")
		add(false, "Starts the YourBook system", "")
		add(true, "Converts videos quickly", "")
	case "android":
		a.Tier, a.Pace, a.Use = 0, Standard, "The YourBook app, together with a box at home or as your only box."
		add(true, "Backs up photos and files", "")
		add(true, "Chats, calls and feed", "")
		add(false, "Stays reachable all day", "Phones put apps to sleep")
	case "web":
		a.Tier, a.Pace, a.Use = 0, Light, "A screen for your box."
		add(true, "Shows your YourBook", "In its browser")
		add(false, "Backs itself up", "")
	case "drive":
		a.Use = "A place for your files."
		add(e.known["wear"] != "yes", "Good for your main backup", map[bool]string{true: "It wears out without warning"}[e.known["wear"] == "yes"])
		add(e.known["usb"] != "yes" && e.known["slow"] != "yes", "Good inside a box that is always on", "")
		add(true, "Good for a second copy", "")
	case "case":
		a.Use = "Connects drives to a computer."
		add(true, "Works with YourBook", "")
	case "mic":
		a.Use = "For calls, group talk and speaking to YourBook."
		add(true, "Works with YourBook", "")
	case "home":
		local := e.known["local"] == "yes"
		a.Use = map[bool]string{true: "YourBook can switch it, without the internet.", false: "YourBook can't switch it directly."}[local]
		add(local, "Works without its maker's servers", "")
		add(local, "Can be used from YourBook", "")
	default:
		a.Use = "YourBook can't run on it."
		add(false, "Runs YourBook", "")
		add(true, "YourBook can show and back up what is on it", "Add it under Backup, as a server")
	}
	return a
}

// computer judges an Intel or AMD computer.
func computer(name string, bits int, memory float64, bays int, video bool) Answer {
	a := Answer{Name: name, Tier: 2, Pace: Standard, Use: "A good box, as long as it stays on.", Rows: []Row{}}
	add := func(ok bool, can, why string) { a.Rows = append(a.Rows, Row{ok, can, why}) }
	switch {
	case bits == 16 || memory < 0.5:
		a.Tier, a.Pace, a.Use = 0, Light, "Too small to run YourBook. It can send its files to your box from DOS."
		add(false, "Runs YourBook", "It needs 512 MB of memory and a 32-bit processor")
		add(true, "Sends its files to your box", "With the small DOS program, over your home network")
		return a
	case bits == 32:
		a.Pace, a.Use = Light, "An old computer can still be a small box."
		add(true, "Runs YourBook", "The 32-bit version, which does only what you ask for")
		add(true, "Starts the YourBook system", "The 32-bit version, also from DOS")
	default:
		if memory >= 7 {
			a.Pace = Full
		} else if memory < 3 {
			a.Pace = Light
		}
		add(true, "Runs YourBook", "")
		add(true, "Starts the YourBook system", "From a USB stick. Secure Boot must be off")
	}
	add(true, "Backs up and shares with friends", "")
	add(bits == 64 && memory >= 3, "Searches inside documents and sorts photos", map[bool]string{true: "", false: "It needs 3 GB of memory"}[bits == 64 && memory >= 3])
	add(bits == 64 && memory >= 3, "Understands your voice", map[bool]string{true: "", false: "It needs 3 GB of memory"}[bits == 64 && memory >= 3])
	add(video, "Converts videos quickly", map[bool]string{true: "", false: "It can do it, but slowly"}[video || bits == 32])
	why := "Connect a USB drive"
	if bays > 0 {
		why = strconv.Itoa(bays)
	}
	add(bays > 0, "Holds 3.5\" drives inside", why)
	return a
}

// Judge answers the three questions for a computer that isn't on the list.
func Judge(bits int, memory float64, bays int) Answer {
	return computer("This computer", bits, memory, max(0, min(bays, 99)), false)
}

var (
	intelCore = regexp.MustCompile(`(?i)\bi[3579][- ]?(\d{3,5})([a-z]{0,3})\b`)
	ultra     = regexp.MustCompile(`(?i)\bcore (ultra )?[3579] \d{3}`)
	celeron   = regexp.MustCompile(`(?i)\b(n100|n95|n97|n200|n305|n150|[jn][345]\d{3})\b`)
	ryzen     = regexp.MustCompile(`(?i)\bryzen\D*[3579]?\D*(\d{4})([a-z]{0,3})\b`)
	nvidia    = regexp.MustCompile(`(?i)\b(gtx|rtx|quadro|geforce)\b\s*(\d{3,4})?`)
	radeon    = regexp.MustCompile(`(?i)\b(rx|radeon)\s*(\d{3,4})?\b`)
	old32     = regexp.MustCompile(`(?i)\b(pentium (ii|iii|2|3|m|pro)|athlon xp|duron|via c3|geode|i?686|celeron m)\b`)
	older     = regexp.MustCompile(`(?i)\b([i80]*[34]86|pentium|k6|8088|8086|80286|286)\b`)
	old64     = regexp.MustCompile(`(?i)\b(core ?2|athlon ?64|phenom|opteron|xeon|pentium (d|dual|g\d+)|athlon ii|fx-?\d{4})\b`)
)

// byPart recognises a processor or graphics card by how it is named.
func byPart(words string) (Answer, bool) {
	name := strings.TrimSpace(words)
	with := func(video bool, note string) (Answer, bool) {
		a := computer(name, 64, 8, 0, video)
		a.Note = strings.TrimSpace("Judged by the processor, with 8 GB of memory. " + note)
		return a, true
	}
	if m := intelCore.FindStringSubmatch(name); m != nil {
		// Four digits and more have the generation in front. Before the second
		// one there was no fast video converter.
		suffix := strings.ToLower(m[2])
		return with(len(m[1]) > 3 && !strings.Contains(suffix, "f"), "")
	}
	if ultra.MatchString(name) || celeron.MatchString(name) {
		return with(true, "")
	}
	if m := ryzen.FindStringSubmatch(name); m != nil {
		suffix := strings.ToLower(m[2])
		return with((m[1][0] >= '7' || strings.ContainsAny(suffix, "guh")) && !strings.Contains(suffix, "f"), "")
	}
	if m := nvidia.FindStringSubmatch(name); m != nil {
		return card(name, strings.ToLower(m[1]) != "geforce" || m[2] == ""), true
	}
	if radeon.MatchString(name) {
		return card(name, true), true
	}
	if old64.MatchString(name) {
		return with(false, "")
	}
	if old32.MatchString(name) {
		a := computer(name, 32, 1, 0, false)
		a.Note = "Judged by the processor, with 1 GB of memory."
		return a, true
	}
	if older.MatchString(name) {
		a := computer(name, 16, 0.1, 0, false)
		return a, true
	}
	return Answer{}, false
}

func card(name string, video bool) Answer {
	return Answer{Name: name, Tier: -1, Use: "A graphics card for the computer your box runs on.", Rows: []Row{
		{true, "Works with YourBook", "YourBook doesn't need one"}, {video, "Converts videos quickly", ""},
	}}
}
