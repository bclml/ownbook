// Package talk carries feed posts, chat messages and mail between boxes.
package talk

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// PersonID is a person's authority fingerprint.
type PersonID string

// Kind separates quick chat from longer mail. Both are delivered the same way.
type Kind string

const (
	Chat Kind = "chat"
	Mail Kind = "mail"
	// Missed is a call nobody answered. A box only ever writes it down for
	// itself: it is never sent or accepted.
	Missed Kind = "missed"
)

const (
	maxPost       = 500
	maxMedia      = 10
	maxChat       = 4_000
	maxMail       = 200_000
	maxSubject    = 200
	maxRecipients = 50
	maxID         = 64
)

// Message is a chat message or a mail to one or more people.
type Message struct {
	ID      string     `json:"id"`
	Kind    Kind       `json:"kind"`
	From    PersonID   `json:"from"`
	To      []PersonID `json:"to"`
	Subject string     `json:"subject,omitempty"`
	Body    string     `json:"body"`
	Sent    time.Time  `json:"sent"`
	// Media and Items work as in a Post: the others look at them on the
	// sender's box.
	Media []Medium `json:"media,omitempty"`
	Items []string `json:"items,omitempty"`
	// Files and FileItems do the same for files that go with a mail.
	Files     []Attachment `json:"files,omitempty"`
	FileItems []string     `json:"fileItems,omitempty"`
	Voice     *Recording   `json:"voice,omitempty"`
	Allow     Allow        `json:"allow,omitempty"`
	// Waiting lists whose box doesn't have it yet. Only the sender's own page
	// gets to see this.
	Waiting []PersonID `json:"waiting,omitempty"`
}

// Allow is what others may do with photos and videos besides looking.
type Allow string

const (
	OnlyLook Allow = ""
	MaySave  Allow = "save"
	MayShare Allow = "share" // also with their own friends
)

func (a Allow) validate() error {
	if a != OnlyLook && a != MaySave && a != MayShare {
		return errors.New("unknown permission")
	}
	return nil
}

// Medium is a photo or a video.
type Medium string

const (
	Photo Medium = "photo"
	Video Medium = "video"
)

func (m Medium) contentType() string {
	if m == Video {
		return "video/mp4"
	}
	return "image/jpeg"
}

// Link points to a video on a creator's public channel.
type Link struct {
	Channel string `json:"channel"` // its key, so the address alone can't fool anyone
	Address string `json:"address"`
	Video   string `json:"video"`
	Title   string `json:"title"`
	Name    string `json:"name"` // of the channel
}

func (l Link) validate() error {
	if !strings.HasPrefix(l.Address, "https://") || len(l.Address) > 500 || len(l.Channel) != 64 || len(l.Video) > maxID {
		return errors.New("bad link")
	}
	return errors.Join(checkText("the title", l.Title, maxSubject), checkText("the channel", l.Name, maxSubject))
}

// Post is a short feed entry.
type Post struct {
	ID     string    `json:"id"`
	Author PersonID  `json:"author"`
	Body   string    `json:"body"`
	Time   time.Time `json:"time"`
	// Media lists the photos and videos. Friends look at them one at a time,
	// on the author's box.
	Media []Medium `json:"media,omitempty"`
	// Items are the author's own names for them. They never leave that box.
	Items []string `json:"items,omitempty"`
	Allow Allow    `json:"allow,omitempty"`
	// Watch is a creator's video that the author recommends.
	Watch *Link `json:"watch,omitempty"`
	// Poll lists what people can choose from. See voteID in reactions.go.
	Poll []string `json:"poll,omitempty"`
	// Until is when a story disappears. Other posts have none.
	Until *time.Time `json:"until,omitempty"`
	// Removed means the author took the post back. Nothing else is left.
	Removed bool `json:"removed,omitempty"`
}

// Extra is what makes a post more than words and pictures.
type Extra struct {
	Poll  []string `json:"poll"`
	Story bool     `json:"story"` // gone after a day
}

const storyTime = 24 * time.Hour

// over reports that a story's time has passed.
func (p Post) over() bool { return p.Until != nil && time.Now().After(*p.Until) }

func checkPoll(choices []string) error {
	if len(choices) == 0 {
		return nil
	}
	if len(choices) < 2 || len(choices) > 8 {
		return errors.New("a poll needs 2 to 8 choices")
	}
	for _, c := range choices {
		if err := checkText("a choice", c, 100); err != nil {
			return err
		}
	}
	return nil
}

func checkText(what, s string, limit int) error {
	switch {
	case strings.TrimSpace(s) == "":
		return fmt.Errorf("%s is empty", what)
	case !utf8.ValidString(s):
		return fmt.Errorf("%s is not valid text", what)
	case utf8.RuneCountInString(s) > limit:
		return fmt.Errorf("%s is longer than %d characters", what, limit)
	}
	return nil
}

func checkID(id string) error {
	if id == "" || len(id) > maxID {
		return errors.New("bad id")
	}
	return nil
}

func checkMedia(media []Medium) error {
	if len(media) > maxMedia {
		return fmt.Errorf("you can add up to %d photos and videos", maxMedia)
	}
	if slices.ContainsFunc(media, func(m Medium) bool { return m != Photo && m != Video }) {
		return errors.New("only photos and videos can be added")
	}
	return nil
}

func (p Post) validate() error {
	if err := errors.Join(checkMedia(p.Media), p.Allow.validate(), checkPoll(p.Poll)); err != nil {
		return err
	}
	if p.Watch != nil {
		if err := p.Watch.validate(); err != nil {
			return err
		}
	}
	if p.Body == "" && (len(p.Media) > 0 || p.Watch != nil) {
		return checkID(p.ID)
	}
	return errors.Join(checkID(p.ID), checkText("post", p.Body, maxPost))
}

func (m Message) validate() error {
	if err := errors.Join(checkID(m.ID), m.Allow.validate()); err != nil {
		return err
	}
	if len(m.To) == 0 || len(m.To) > maxRecipients {
		return fmt.Errorf("a message needs 1 to %d recipients", maxRecipients)
	}
	seen := map[PersonID]bool{m.From: true}
	for _, to := range m.To {
		if to == "" || len(to) > maxID || seen[to] {
			return errors.New("bad or repeated recipient")
		}
		seen[to] = true
	}
	switch m.Kind {
	case Chat:
		if len(m.Files) > 0 {
			return errors.New("files go in a mail")
		}
		if m.Voice != nil && m.Body == "" && m.Subject == "" && len(m.Media) == 0 {
			return m.Voice.validate()
		}
		if m.Subject != "" || m.Voice != nil {
			return errors.New("chat messages have no subject")
		}
		if err := checkMedia(m.Media); err != nil || m.Body == "" && len(m.Media) > 0 {
			return err
		}
		return checkText("message", m.Body, maxChat)
	case Mail:
		if len(m.Media) > 0 {
			return errors.New("photos and videos go in a chat")
		}
		if m.Voice != nil || len(m.Files) > maxFiles {
			return fmt.Errorf("a mail can have up to %d files", maxFiles)
		}
		for _, f := range m.Files {
			if err := f.validate(); err != nil {
				return err
			}
		}
		if m.Body == "" && len(m.Files) > 0 {
			return checkText("subject", m.Subject, maxSubject)
		}
		return errors.Join(checkText("subject", m.Subject, maxSubject), checkText("mail", m.Body, maxMail))
	}
	return fmt.Errorf("unknown kind %q", string(m.Kind))
}

// Participants is everyone in the conversation, in a fixed order. Messages
// with equal participants belong to the same chat.
func (m Message) Participants() []PersonID {
	all := append(slices.Clone(m.To), m.From)
	slices.Sort(all)
	return all
}
