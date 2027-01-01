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
)

const (
	maxPost       = 500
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
}

// Post is a short feed entry.
type Post struct {
	ID     string    `json:"id"`
	Author PersonID  `json:"author"`
	Body   string    `json:"body"`
	Time   time.Time `json:"time"`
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

func (p Post) validate() error {
	return errors.Join(checkID(p.ID), checkText("post", p.Body, maxPost))
}

func (m Message) validate() error {
	if err := checkID(m.ID); err != nil {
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
		if m.Subject != "" {
			return errors.New("chat messages have no subject")
		}
		return checkText("message", m.Body, maxChat)
	case Mail:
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
