package web

import (
	"context"
	"net/http"
	"strings"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/house"
	"github.com/bclml/yourbook/src/linked"
	"github.com/bclml/yourbook/src/phone"
	"github.com/bclml/yourbook/src/talk"
)

// featurePaths says which requests belong to a feature that can be switched off
// for a person. A word also stands for everything that starts with it and "-"
// or "/". When you add a feature or an action, look here too: what isn't listed
// works for everyone.
//
// Restoring, looking at the library, and moving out are never switched off.
// People's things stay theirs.
var featurePaths = map[string]string{}

func init() {
	for feature, words := range map[string]string{
		box.BackupFeature: "backup plan server bring library/add library-batch online-copy keep-at same-now same-set upload/ready upload/latest upload/piece upload/finish upload/same upload/folder-put",
		house.Phone:       "phone",
		house.Social: `post unpost react send mail-file voice-message voice call call-decline invite join accept greet
			switches group-new group-invite group-channel group-channel-del group-say group-helper guest-link`,
		house.Watch: "watch channel music podcast podcasts",
		house.Shop:  "shop",
		house.Smart: "smart",
		house.Radio: "radio",
	} {
		for _, word := range strings.Fields(words) {
			featurePaths[word] = feature
		}
	}
}

// featureOf finds the feature for a path, or "".
func featureOf(path string) string {
	name, ok := strings.CutPrefix(path, "/api/")
	for ok && name != "" {
		if feature := featurePaths[name]; feature != "" {
			return feature
		}
		name = name[:max(strings.LastIndexAny(name, "-/"), 0)]
	}
	return ""
}

// gate stops what a person may not use, before anything else sees the request.
func (s *Server) gate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		feature, who := featureOf(r.URL.Path), signedIn(r.Context())
		if strings.HasPrefix(r.URL.Path, "/api/upload/") { // those say with a pass who they are
			if _, ok := homelink.From(r.Context()); ok {
				who, _, _ = strings.Cut(r.Header.Get(linked.PassHeader), ":")
			}
		}
		// Without a name nothing here works anyway.
		if feature != "" && who != "" && !s.house.May(who, feature) {
			answer(w, http.StatusForbidden, map[string]string{"error": "whoever runs this box has switched this off for you"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// without leaves out of the page what its person may not use.
func (s *Server) without(p page) page {
	if !s.house.May(p.Person, house.Social) {
		p.Feed, p.Chat, p.Mail = []talk.Post{}, []talk.Message{}, []talk.Message{}
		p.Reactions, p.Groups, p.Calls = p.Reactions[:0], p.Groups[:0], p.Calls[:0]
	}
	if !s.house.May(p.Person, house.Phone) {
		p.Line = (*phone.Live)(nil)
	}
	if !s.house.May(p.Person, house.Shop) {
		p.Orders = 0
	}
	if !s.house.May(p.Person, house.Radio) {
		p.Radio, p.RadioNew = false, 0
	}
	return p
}

type joinAnswer struct {
	Key     string   `json:"key"`
	Yes     bool     `json:"yes"`
	Young   bool     `json:"young"`
	Without []string `json:"without"`
}

type featureChoice struct {
	ID      string   `json:"id"`
	Without []string `json:"without"`
}

func (s *Server) features(mux *http.ServeMux) {
	// Someone without an account here can only ask, and see the answer.
	handle(mux, "join-ask", func(_ http.ResponseWriter, _ *http.Request, in entry) (entered, error) {
		secret, err := s.house.AskToJoin(in.Name)
		return entered{Code: secret}, err
	})
	handle(mux, "join-wait", func(_ http.ResponseWriter, _ *http.Request, in entry) (entered, error) {
		code, err := s.house.Joined(in.Code)
		return entered{Code: code}, err
	})
	act(s, mux, "join-answer", func(ctx context.Context, _ *box.Box, in joinAnswer) (none, error) {
		return none{}, s.house.AnswerJoiner(signedIn(ctx), in.Key, in.Yes, in.Young, in.Without...)
	})
	act(s, mux, "person-features", func(ctx context.Context, _ *box.Box, in featureChoice) (none, error) {
		return none{}, s.house.SetFeatures(signedIn(ctx), in.ID, in.Without)
	})
}
