package house

import (
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Nobody gets onto a box without whoever runs it. They hand out a join code, or
// answer someone who asks from a computer or phone that can already reach the
// box. A yes makes a join code for that person, so there is one way in only.
//
// This is kept in memory. After a restart, people ask again.

const maxJoiners = 5

// Joiner is someone who wants to join.
type Joiner struct {
	Key  string    `json:"key"`
	Name string    `json:"name"`
	At   time.Time `json:"at"`
	code string
	no   bool
}

func (h *House) joinersNow() []Joiner { // with h.mu held
	h.joiners = slices.DeleteFunc(h.joiners, func(j Joiner) bool { return time.Since(j.At) > time.Hour })
	return h.joiners
}

// AskToJoin tells whoever runs the box. The answer is for Joined. Only the
// person who asked has it, so nobody else can use their permission.
func (h *House) AskToJoin(name string) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" || utf8.RuneCountInString(name) > 60 {
		return "", errors.New("type your name")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.list.People) == 0 {
		return "", errors.New("nobody runs this box yet")
	}
	waiting := 0
	for _, j := range h.joinersNow() {
		if j.code == "" && !j.no {
			waiting++
		}
	}
	if waiting >= maxJoiners || len(h.joiners) >= 4*maxJoiners {
		return "", errors.New("too many people are asking. Try again later")
	}
	secret := rand.Text()
	h.joiners = append(h.joiners, Joiner{Key: joinHash(secret), Name: name, At: time.Now()})
	return secret, nil
}

// Joined returns the join code after a yes, and "" while there is no answer.
func (h *House) Joined(secret string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, j := range h.joinersNow() {
		if j.Key == joinHash(secret) {
			if j.no {
				return "", errors.New("the person who runs this box said no")
			}
			return j.code, nil
		}
	}
	return "", errors.New("nobody answered. Ask again")
}

// Joiners lists who is waiting for an answer, for whoever runs the box.
func (h *House) Joiners(by string) []Joiner {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := []Joiner{}
	if h.list.runner(by) != nil {
		return out
	}
	for _, j := range h.joinersNow() {
		if j.code == "" && !j.no {
			out = append(out, Joiner{Key: j.Key, Name: j.Name, At: j.At})
		}
	}
	return out
}

// AnswerJoiner says yes or no.
func (h *House) AnswerJoiner(by, key string, yes, young bool, without ...string) error {
	if !slices.ContainsFunc(h.Joiners(by), func(j Joiner) bool { return j.Key == key }) {
		return errors.New("they are not waiting any more")
	}
	code := ""
	if yes {
		var err error
		if code, err = h.JoinCode(by, young, without...); err != nil {
			return err
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range h.joiners {
		if h.joiners[i].Key == key {
			h.joiners[i].code, h.joiners[i].no = code, !yes
		}
	}
	return nil
}
