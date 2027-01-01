package talk

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/bclml/yourbook/src/share"
)

// Files go with mail. They stay on the sender's box, which gives them to the
// people the mail was sent to, whenever they want to save one. Unlike photos in
// posts, they are meant to be kept.
//
// Voice messages are short, so they travel inside the message.

const (
	maxFiles = 20
	maxVoice = 300 << 10 // about two minutes, and small enough to wait at a friend's box
)

// Attachment is a file that goes with a mail.
type Attachment struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

func (a Attachment) validate() error {
	if a.Size < 0 || strings.ContainsAny(a.Name, `/\:`) || strings.Trim(a.Name, ". ") == "" || strings.ContainsFunc(a.Name, unicode.IsControl) {
		return errors.New("bad file name")
	}
	return checkText("the file name", a.Name, maxSubject)
}

// Recording is a voice message.
type Recording struct {
	Type    string `json:"type"`
	Seconds int    `json:"seconds"`
	Sound   []byte `json:"sound,omitempty"`
}

// recordings are the only kinds a browser may be handed.
var recordings = []string{"audio/webm", "audio/ogg", "audio/mp4"}

func (r Recording) validate() error {
	if !slices.Contains(recordings, r.Type) || r.Seconds < 0 || r.Seconds > 600 || len(r.Sound) == 0 || len(r.Sound) > maxVoice {
		return errors.New("a voice message can be up to two minutes long")
	}
	return nil
}

// travelling is a message as it leaves this box. The names of things in this
// person's library are their own.
func (m Message) travelling() Message {
	m.Items, m.FileItems, m.Waiting = nil, nil, nil
	return m
}

// SendFiles sends a mail with files. Items are this person's own names for them.
func (s *Service) SendFiles(to []PersonID, subject, body string, files []Attachment, items []string) (Message, error) {
	if len(files) != len(items) {
		return Message{}, errors.New("each file needs a name")
	}
	return s.send(Message{Kind: Mail, To: slices.Clone(to), Subject: subject, Body: body, Files: files, FileItems: items})
}

// SendVoice sends a voice message.
func (s *Service) SendVoice(to []PersonID, r Recording) (Message, error) {
	return s.send(Message{Kind: Chat, To: slices.Clone(to), Voice: &r})
}

// ServeVoice plays a voice message to the person at this box.
func (s *Service) ServeVoice(w http.ResponseWriter, r *http.Request, from PersonID, id string) error {
	m, ok := s.message(from, id)
	if !ok || m.Voice == nil {
		return errors.New("no such voice message")
	}
	w.Header().Set("Content-Type", m.Voice.Type)
	http.ServeContent(w, r, "", m.Sent, strings.NewReader(string(m.Voice.Sound)))
	return nil
}

// sendMessageFile only answers the people the mail was sent to.
func (s *Service) sendMessageFile(w http.ResponseWriter, r *http.Request, from PersonID) {
	m, ok := s.message(s.me, r.URL.Query().Get("message"))
	n, err := strconv.Atoi(r.URL.Query().Get("n"))
	if err != nil || !ok || !slices.Contains(m.To, from) || s.giveFile(w, r, m, n) != nil {
		http.Error(w, "not available", http.StatusNotFound)
	}
}

func (s *Service) giveFile(w http.ResponseWriter, r *http.Request, m Message, n int) error {
	if n < 0 || n >= len(m.FileItems) || len(m.FileItems) != len(m.Files) {
		return errors.New("no such file")
	}
	content, err := s.original(m.FileItems[n])
	if err != nil {
		return err
	}
	defer content.Close()
	toSave(w.Header(), m.Files[n])
	http.ServeContent(steady{w}, r, "", time.Time{}, content)
	return nil
}

// toSave makes a browser save a file, and never open it as part of a page.
func toSave(h http.Header, a Attachment) {
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": a.Name}))
}

// ServeMessageFile gives the person at this box a file from a mail.
func (s *Service) ServeMessageFile(w http.ResponseWriter, r *http.Request, from PersonID, id string, n int) error {
	m, ok := s.message(from, id)
	if !ok || n < 0 || n >= len(m.Files) {
		return errors.New("no such file")
	}
	if from == s.me {
		return s.giveFile(w, r, m, n)
	}
	return s.fetch(w, r, from, share.Messages, "/file", url.Values{"message": {id}, "n": {strconv.Itoa(n)}}, func(h http.Header) { toSave(h, m.Files[n]) })
}

// Original opens one of the owner's things just as it is.
type Original func(item string) (io.ReadSeekCloser, error)
