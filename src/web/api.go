package web

import (
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/groups"
	"github.com/bclml/yourbook/src/hardware"
	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/house"
	"github.com/bclml/yourbook/src/online"
	"github.com/bclml/yourbook/src/phone"
	"github.com/bclml/yourbook/src/share"
	"github.com/bclml/yourbook/src/sponsor"
	"github.com/bclml/yourbook/src/talk"
	"github.com/bclml/yourbook/src/voice"
)

type none struct{}

type page struct {
	Tag       string          `json:"tag"`   // changes with anything below
	Ready     bool            `json:"ready"` // signed in
	People    []house.Person  `json:"people"`
	Person    string          `json:"person"`
	Me        talk.PersonID   `json:"me"`
	Status    box.Status      `json:"status"`
	Friends   []box.Friend    `json:"friends"`
	Features  []share.Feature `json:"features"`
	Feed      []talk.Post     `json:"feed"`
	Reactions []talk.Reaction `json:"reactions"`
	Saved     [][2]string     `json:"saved"` // posts with a bookmark
	Chat      []talk.Message  `json:"chat"`
	Mail      []talk.Message  `json:"mail"`
	Waiting   int             `json:"waiting"`
	Radio     bool            `json:"radio"` // one is connected to the box
	RadioNew  int             `json:"radioNew"`
	Groups    []groups.View   `json:"groups"`
	Sponsors  []sponsor.Card  `json:"sponsors"`
	Drives    []string        `json:"drives"` // that need attention
	Calls     []voice.Call    `json:"calls"`  // ringing now
	Line      *phone.Live     `json:"line"`   // a call with an ordinary phone number
	Remote    bool            `json:"remote"` // seen from a linked computer
	Home      *homeStatus     `json:"home,omitempty"`
	Browser   bool            `json:"browser"` // a device that has nothing but a browser
	Machine   bool            `json:"machine"` // can change this machine
	Placed    bool            `json:"placed"`  // there is a folder for everyone's backups
	Pleas     []box.Plea      `json:"pleas"`   // friends who forgot their password
	Joiners   []house.Joiner  `json:"joiners"` // want to join this box, for whoever runs it
	Asking    []box.Asking    `json:"asking"`  // my new friends who wait for an adult
	Orders    int             `json:"orders"`  // in my shop, waiting for me
	Approve   []house.Waiting `json:"approve"` // young people's new friends, for me to approve
}

type posted struct {
	talk.Post
	Sent []online.Sent `json:"sent,omitempty"`
}

type codeText struct {
	Code     string         `json:"code"`
	Switches share.Switches `json:"switches,omitempty"`
}

type friendRequest struct {
	ID       string         `json:"id"`
	Switches share.Switches `json:"switches"`
}

type letter struct {
	Kind    talk.Kind       `json:"kind"`
	To      []talk.PersonID `json:"to"`
	Subject string          `json:"subject"`
	Body    string          `json:"body"`
	Items   []string        `json:"items"` // photos and videos for a chat, files for a mail
	Allow   talk.Allow      `json:"allow"`
}

// reaction is a like, a new reply, or with an ID the reply to delete.
type reaction struct {
	Author talk.PersonID `json:"author"`
	Post   string        `json:"post"`
	Like   bool          `json:"like"`
	Body   string        `json:"body"`
	From   talk.PersonID `json:"from"`
	ID     string        `json:"id"`
	Vote   *int          `json:"vote"`
}

type restoreRequest struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	Into string `json:"into"`
}

type restoreAnswer struct {
	Files    int      `json:"files"`
	Problems []string `json:"problems"`
}

func (s *Server) api(mux *http.ServeMux) {
	s.news(mux)
	mux.HandleFunc("GET /api/page", func(w http.ResponseWriter, r *http.Request) {
		p, err := s.page(r.Context())
		var data []byte
		if err == nil {
			data, err = json.Marshal(p)
		}
		if err != nil {
			answer(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		sum := sha256.Sum256(data)
		p.Tag = hex.EncodeToString(sum[:12])
		if r.URL.Query().Get("have") == p.Tag {
			answer(w, http.StatusOK, map[string]bool{"same": true})
			return
		}
		squeezed(w, r, p)
	})
	mux.HandleFunc("GET /api/versions", func(w http.ResponseWriter, r *http.Request) {
		b, err := s.house.Box(signedIn(r.Context()))
		var versions []box.Version
		if err == nil {
			versions, err = b.Versions()
		}
		if err != nil && versions == nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		warning := ""
		if err != nil {
			warning = err.Error()
		}
		answer(w, http.StatusOK, map[string]any{"versions": versions, "warning": warning})
	})
	act(s, mux, "plan", func(_ context.Context, b *box.Box, in box.BackupPlan) (none, error) {
		in.Store = "" // moving it is something else, see folder.go
		return none{}, b.SetPlan(in)
	})
	act(s, mux, "backup", func(_ context.Context, b *box.Box, _ none) (none, error) {
		if b.Status().Busy {
			return none{}, errors.New("a backup or restore is already running")
		}
		// It can take hours, so it must outlive this request. The page shows
		// the result, including any problems.
		s.tasks.Go(func() { b.BackUp(s.ctx) })
		return none{}, nil
	})
	act(s, mux, "restore", func(ctx context.Context, b *box.Box, in restoreRequest) (restoreAnswer, error) {
		n, problems, err := b.Restore(ctx, in.ID, in.Path, in.Into)
		return restoreAnswer{n, problems}, err
	})
	act(s, mux, "helper", func(_ context.Context, b *box.Box, in struct {
		On bool `json:"on"`
	}) (none, error) {
		return none{}, b.SetHelper(in.On)
	})
	act(s, mux, "invite", func(_ context.Context, b *box.Box, in codeText) (codeText, error) {
		if err := known(in.Switches); err != nil {
			return codeText{}, err
		}
		code, err := b.Invite(in.Switches)
		return codeText{Code: code}, err
	})
	act(s, mux, "join", func(_ context.Context, b *box.Box, in codeText) (codeText, error) {
		if err := known(in.Switches); err != nil {
			return codeText{}, err
		}
		code, err := b.Join(in.Code, in.Switches)
		return codeText{Code: code}, err
	})
	act(s, mux, "accept", func(_ context.Context, b *box.Box, in codeText) (none, error) {
		return none{}, b.Accept(in.Code)
	})
	act(s, mux, "switches", func(_ context.Context, b *box.Box, in friendRequest) (none, error) {
		if err := known(in.Switches); err != nil {
			return none{}, err
		}
		return none{}, b.SetSwitches(in.ID, in.Switches)
	})
	act(s, mux, "remove", func(_ context.Context, b *box.Box, in friendRequest) (none, error) {
		return none{}, b.Remove(in.ID)
	})
	act(s, mux, "post", func(ctx context.Context, b *box.Box, in struct {
		Body  string     `json:"body"`
		Items []string   `json:"items"` // photos and videos from the library
		Also  []string   `json:"also"`  // accounts on other sites
		Allow talk.Allow `json:"allow"`
		talk.Extra
	}) (posted, error) {
		p, sent, err := b.PublishAlso(ctx, in.Body, in.Items, in.Also, in.Allow, in.Extra)
		return posted{p, sent}, err
	})
	act(s, mux, "unpost", func(_ context.Context, b *box.Box, in named) (none, error) {
		return none{}, b.Talk().Retract(in.ID)
	})
	act(s, mux, "post-save", func(_ context.Context, b *box.Box, in reaction) (none, error) {
		return none{}, b.Talk().Save(in.Author, in.Post, in.Like)
	})
	act(s, mux, "react", func(_ context.Context, b *box.Box, in reaction) (none, error) {
		defer b.Wake()
		switch {
		case in.ID != "":
			return none{}, b.Talk().Unreply(in.Author, in.Post, in.From, in.ID)
		case in.Vote != nil:
			return none{}, b.Talk().Vote(in.Author, in.Post, *in.Vote)
		case in.Body != "":
			return none{}, b.Talk().Reply(in.Author, in.Post, in.Body)
		}
		return none{}, b.Talk().Like(in.Author, in.Post, in.Like)
	})
	act(s, mux, "send-voice", func(_ context.Context, b *box.Box, in struct {
		To    []talk.PersonID `json:"to"`
		Voice talk.Recording  `json:"voice"`
	}) (none, error) {
		defer b.Wake()
		_, err := b.Talk().SendVoice(in.To, in.Voice)
		return none{}, err
	})
	act(s, mux, "send", func(_ context.Context, b *box.Box, in letter) (talk.Message, error) {
		var m talk.Message
		var err error
		if len(in.Items) > 0 && in.Kind == talk.Chat {
			m, err = b.SendMedia(in.To, in.Body, in.Items, in.Allow)
		} else if len(in.Items) > 0 && in.Kind == talk.Mail {
			m, err = b.SendFiles(in.To, in.Subject, in.Body, in.Items)
		} else {
			m, err = b.Talk().Send(in.Kind, in.To, in.Subject, in.Body)
		}
		if err == nil {
			b.Wake()
		}
		return m, err
	})
}

// squeezed answers in fewer bytes: years of messages are mostly words.
func squeezed(w http.ResponseWriter, r *http.Request, v any) {
	w.Header().Set("Content-Type", "application/json")
	if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		answer(w, http.StatusOK, v)
		return
	}
	w.Header().Set("Content-Encoding", "gzip")
	z := gzip.NewWriter(w)
	_ = json.NewEncoder(z).Encode(v) // the browser may be gone
	_ = z.Close()
}

func known(s share.Switches) error {
	for f := range s {
		if _, err := f.Port(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) page(ctx context.Context) (page, error) {
	person, people := signedIn(ctx), append([]house.Person{}, s.house.People()...)
	for i := range people {
		people[i].MoveTo = "" // names a folder, which is nobody else's business
	}
	b, err := s.house.Box(person)
	if err != nil {
		return page{People: people, Placed: s.house.Folder() != "", Remote: homelink.Marked(ctx), Browser: homelink.Browser(ctx)}, nil // not signed in
	}
	me, err := b.Owner().Fingerprint()
	if err != nil {
		return page{}, err
	}
	friends, err := b.Friends()
	if err != nil {
		return page{}, err
	}
	asking, err := b.Asking()
	if err != nil {
		return page{}, err
	}
	approve, err := s.house.Waiting(person)
	if err != nil {
		return page{}, err
	}
	sponsors, drives := []sponsor.Card{}, []string{}
	young := slices.ContainsFunc(people, func(p house.Person) bool { return p.ID == person && p.Adult != "" })
	if s.tools.Sponsors != nil && !young {
		sponsors = s.tools.Sponsors.Cards()
	}
	if s.tools.Watch != nil && s.runner(ctx) {
		for _, d := range s.tools.Watch.Disks() {
			if d.Health == hardware.Worn || d.Health == hardware.Failing {
				drives = append(drives, cmp.Or(d.Name, "A drive"))
			}
		}
	}
	t := b.Talk()
	return s.without(page{
		Placed:   s.house.Folder() != "",
		Browser:  homelink.Browser(ctx),
		Sponsors: sponsors, Drives: drives,
		Ready: true, People: people, Person: person, Me: talk.PersonID(me), Status: b.Status(), Friends: friends, Features: share.All(), Orders: b.Shop().Waiting(), Saved: b.Talk().Saved(),
		Feed: t.Feed(), Reactions: t.Reactions(), Chat: t.Messages(talk.Chat), Mail: t.Messages(talk.Mail), Waiting: t.Waiting(),
		Remote: homelink.Marked(ctx), Home: s.homeStatus(ctx), Machine: s.machine != nil && s.runner(ctx),
		Radio: s.house.Air().State().Port != "", RadioNew: b.Radio().News(),
		Groups: b.Groups().Groups(), Calls: b.Voice().Ringing(), Line: b.Phone().Live(), Asking: asking, Approve: approve, Pleas: b.Pleas(), Joiners: s.house.Joiners(person),
	}), nil
}
