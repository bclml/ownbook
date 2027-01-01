package channel

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// Statistics are totals per month. Nothing in them says what one person
// watched: to count unique viewers, only short scrambled marks are kept, and
// only until the month ends. Viewers' browsers and boxes report what they
// played, so the numbers depend on those being honest.

// steps is how finely a video is divided to see where people stop.
const steps = 20

const statsLabel = "ownbook channel statistics"

// Count is one video in one month.
type Count struct {
	Views   int             `json:"views"`
	Viewers int             `json:"viewers"`
	Watched int64           `json:"watched"` // seconds
	Reached [steps + 1]int  `json:"reached"` // views that got this far; the last is the end
	Bytes   int64           `json:"bytes"`   // sent by this channel
	Spread  int64           `json:"spread"`  // sent by other viewers' boxes, as reported
	marks   map[uint64]bool // viewers this month
}

// AdCount is one ad in one month.
type AdCount struct {
	Shown     int `json:"shown"`
	Completed int `json:"completed"`
	Clicked   int `json:"clicked"`
}

// Month is everything counted in one month.
type Month struct {
	Videos   map[string]*Count   `json:"videos"`
	Ads      map[string]*AdCount `json:"ads"`
	Networks map[string]int64    `json:"networks"` // seconds watched by each network's subscribers
	Most     int                 `json:"most"`     // viewers at the same time
}

type stats struct {
	Salt   []byte              `json:"salt"`
	Months map[string]*Month   `json:"months"`
	Marks  map[string][]uint64 `json:"marks"` // for this month only
	Names  map[string]string   `json:"names"` // of videos that were removed, too
}

// viewing is one person watching one video now.
type viewing struct {
	video   string
	last    time.Time
	started bool
	reached int
	ad      string // the ad being shown
}

func (c *Channel) loadStats() error {
	data, err := c.lock.Read(filepath.Join(c.dir, "statistics.json"), statsLabel)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("channel statistics: %w", err)
	}
	if err == nil {
		if err := json.Unmarshal(data, &c.stats); err != nil {
			return fmt.Errorf("channel statistics: %w", err)
		}
	}
	if c.stats.Months == nil {
		c.stats.Months = map[string]*Month{}
	}
	if c.stats.Names == nil {
		c.stats.Names = map[string]string{}
	}
	if len(c.stats.Salt) == 0 {
		c.stats.Salt = newSalt()
	}
	for id, marks := range c.stats.Marks {
		count := c.month().count(id)
		for _, m := range marks {
			count.marks[m] = true
		}
	}
	return nil
}

func (c *Channel) saveStats() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, v := range c.live {
		if time.Since(v.last) > time.Minute {
			delete(c.live, id)
		}
	}
	if !c.dirty {
		return nil
	}
	c.stats.Marks = map[string][]uint64{}
	for id, count := range c.month().Videos {
		for m := range count.marks {
			c.stats.Marks[id] = append(c.stats.Marks[id], m)
		}
	}
	data, err := json.Marshal(c.stats)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return err
	}
	if err := c.lock.Write(filepath.Join(c.dir, "statistics.json"), statsLabel, data); err != nil {
		return err
	}
	c.dirty = false
	return nil
}

func (c *Channel) month() *Month {
	name := time.Now().UTC().Format("2006-01")
	m := c.stats.Months[name]
	if m == nil {
		m = &Month{}
		c.stats.Months[name] = m
		c.stats.Salt = newSalt() // last month's marks mean nothing now
	}
	if m.Videos == nil {
		m.Videos = map[string]*Count{}
	}
	if m.Ads == nil {
		m.Ads = map[string]*AdCount{}
	}
	if m.Networks == nil {
		m.Networks = map[string]int64{}
	}
	return m
}

func (m *Month) count(id string) *Count {
	v := m.Videos[id]
	if v == nil {
		v = &Count{}
		m.Videos[id] = v
	}
	if v.marks == nil {
		v.marks = map[uint64]bool{}
	}
	return v
}

func (m *Month) ad(id string) *AdCount {
	a := m.Ads[id]
	if a == nil {
		a = &AdCount{}
		m.Ads[id] = a
	}
	return a
}

// Seen is what a viewer's page reports about every ten seconds.
type Seen struct {
	View    string `json:"view"` // random, for this one viewing
	Video   string `json:"video"`
	Seconds int    `json:"seconds"` // watched since the last report
	Reached int    `json:"reached"` // furthest step, 0 to 20
	Spread  int64  `json:"spread"`  // bytes that came from other boxes
	// Ad events: "shown", "completed" or "clicked".
	Ad    string `json:"ad"`
	Event string `json:"event"`
}

// Saw counts a report.
func (c *Channel) Saw(viewer string, in Seen) error {
	if len(in.View) < 16 || len(in.View) > 64 || in.Seconds < 0 || in.Reached < 0 || in.Reached > steps || in.Spread < 0 {
		return errors.New("not understood")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	v := c.s.Videos[in.Video]
	if v == nil {
		return errors.New("no such video")
	}
	g, ok := c.may(viewer, v)
	if !ok {
		return errors.New("not yours to watch")
	}
	now := time.Now()
	m := c.month()
	live := c.live[in.View]
	if live == nil {
		if len(c.live) > 100_000 {
			return errors.New("too busy")
		}
		live = &viewing{video: in.Video, last: now, reached: -1}
		c.live[in.View] = live
	}
	if live.video != in.Video {
		return errors.New("not understood")
	}
	c.dirty = true
	if ad := c.s.Videos[in.Ad]; in.Ad != "" && ad != nil && ad.Sponsor != "" {
		c.stats.Names[in.Ad] = ad.Sponsor + ": " + ad.Title
		count := m.ad(in.Ad)
		switch {
		case in.Event == "shown" && live.ad == "":
			live.ad = in.Ad
			count.Shown++
		case in.Event == "completed" && live.ad == in.Ad:
			live.ad = "done"
			count.Completed++
		case in.Event == "clicked" && live.ad != "clicked":
			live.ad = "clicked"
			count.Clicked++
		}
		live.last = now
		return nil
	}
	// Nobody watches more seconds than have passed.
	seconds := min(int64(in.Seconds), int64(now.Sub(live.last).Seconds())+2)
	live.last = now
	c.stats.Names[in.Video] = v.Title
	count := m.count(in.Video)
	if !live.started {
		live.started = true
		count.Views++
		if mark := c.mark(viewer, in.View); !count.marks[mark] {
			count.marks[mark] = true
			count.Viewers++
		}
	}
	count.Watched += seconds
	count.Spread += min(in.Spread, v.Size)
	for live.reached < in.Reached {
		live.reached++
		count.Reached[live.reached]++
	}
	if id, ok := isNetwork(g.What); ok {
		m.Networks[id] += seconds
	}
	busy := 0
	for _, o := range c.live {
		if now.Sub(o.last) < 30*time.Second {
			busy++
		}
	}
	m.Most = max(m.Most, busy)
	return nil
}

func (c *Channel) sent(video string, n int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n > 0 && c.s.Videos[video] != nil {
		c.month().count(video).Bytes += n
		c.dirty = true
	}
}

// Report is everything the creator sees about numbers.
type Numbers struct {
	Months map[string]*Month `json:"months"`
	Names  map[string]string `json:"names"`
	Sales  []Sale            `json:"sales"`
	Now    int               `json:"now"` // watching now
}

// Numbers returns the statistics. They hold no names of viewers.
func (c *Channel) Numbers() (out Numbers, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, v := range c.live {
		if time.Since(v.last) < 30*time.Second {
			out.Now++
		}
	}
	data, err := json.Marshal(struct {
		Months map[string]*Month `json:"months"`
		Names  map[string]string `json:"names"`
		Sales  []Sale            `json:"sales"`
	}{c.stats.Months, c.stats.Names, append([]Sale{}, c.s.Sales...)})
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(data, &out) // a copy, as it is used without the lock
	return out, err
}

// CSV writes the numbers for a spreadsheet: "videos", "money" or "ads".
func (c *Channel) CSV(w io.Writer, which string) error {
	n, err := c.Numbers()
	if err != nil {
		return err
	}
	out := csv.NewWriter(w)
	row := func(cells ...any) {
		line := make([]string, len(cells))
		for i, cell := range cells {
			line[i] = fmt.Sprint(cell)
			// A title must not become a formula in the spreadsheet.
			if s, ok := cell.(string); ok && s != "" && (s[0] == '=' || s[0] == '+' || s[0] == '-' || s[0] == '@') {
				line[i] = "'" + s
			}
		}
		out.Write(line)
	}
	switch which {
	case "videos":
		row("Month", "Video", "Views", "Viewers", "Minutes watched", "Views that reached the middle", "Views that reached the end", "MB sent", "MB sent by viewers' boxes")
		for _, month := range sortedKeys(n.Months) {
			for _, id := range sortedKeys(n.Months[month].Videos) {
				v := n.Months[month].Videos[id]
				row(month, n.Names[id], v.Views, v.Viewers, v.Watched/60, v.Reached[steps/2], v.Reached[steps], v.Bytes>>20, v.Spread>>20)
			}
		}
	case "ads":
		row("Month", "Ad", "Shown", "Completed", "Clicked")
		for _, month := range sortedKeys(n.Months) {
			for _, id := range sortedKeys(n.Months[month].Ads) {
				a := n.Months[month].Ads[id]
				row(month, n.Names[id], a.Shown, a.Completed, a.Clicked)
			}
		}
	case "money":
		c.mu.Lock()
		names := map[string]string{}
		for _, t := range c.s.Tiers {
			names["tier:"+t.ID] = t.Name
		}
		for id, v := range c.s.Videos {
			names["video:"+id] = v.Title
		}
		labels := map[string]string{}
		for _, o := range c.s.Codes {
			labels[o.ID] = o.Label
		}
		currency := c.s.Currency
		c.mu.Unlock()
		row("Date", "What", "Kind", "Amount", "Currency", "Code")
		for _, s := range n.Sales {
			name := names[s.What]
			if name == "" {
				name = "Removed"
			}
			row(s.At.Format("2006-01-02"), name, s.Kind, json.Number(strconv.FormatFloat(float64(s.Amount)/100, 'f', 2, 64)), currency, labels[s.Code])
		}
	default:
		return errors.New("choose videos, money or ads")
	}
	out.Flush()
	return out.Error()
}
