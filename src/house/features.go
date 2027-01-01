package house

import (
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/bclml/yourbook/src/box"
)

// Whoever runs the box chooses what each person can use on it. The list says
// what they may NOT use, so that everyone has a feature that is added later.
// The box itself checks this, at the door for the page (package web, may.go)
// and in its own work. Hiding a button alone would stop nobody.
const (
	Social = "social" // feed, friends, chats, groups and mail
	Phone  = "phone"  // ordinary phone numbers and extensions
	Watch  = "watch"  // films, channels, music and podcasts
	Shop   = "shop"
	Smart  = "smart" // lights and other things at home
	Radio  = "radio"
)

// Features lists them all. Everything else on the box is for everyone.
func Features() []string {
	return []string{box.BackupFeature, Phone, Social, Watch, Smart, Radio, Shop}
}

func checkFeatures(without []string) ([]string, error) {
	for _, f := range without {
		if !slices.Contains(Features(), f) {
			return nil, fmt.Errorf("there is no feature %q", f)
		}
	}
	out := slices.Clone(without)
	slices.Sort(out)
	return slices.Compact(out), nil
}

// May reports whether someone can use a feature.
func (h *House) May(id, feature string) bool {
	p, err := h.person(id)
	return err == nil && (p.Runner || !slices.Contains(p.Without, feature))
}

// SetFeatures changes what someone can't use. It counts at once. Nothing they
// have is deleted.
func (h *House) SetFeatures(by, id string, without []string) error {
	without, err := checkFeatures(without)
	if err != nil {
		return err
	}
	return h.change(func(l *list) error {
		if err := l.runner(by); err != nil {
			return err
		}
		p, err := l.find(id)
		if err != nil {
			return err
		}
		if p.Runner {
			return errors.New("the person who runs this box can use everything")
		}
		p.Without = without
		return nil
	})
}

// JoinCode lets one more person have a section. Only whoever runs the box can
// make one. With young set, they will approve that person's new friends.
func (h *House) JoinCode(by string, young bool, without ...string) (string, error) {
	without, err := checkFeatures(without)
	if err != nil {
		return "", err
	}
	code := rand.Text()
	return code, h.change(func(l *list) error {
		p, err := l.find(by)
		if err != nil {
			return err
		}
		if !p.Runner {
			return errors.New("only the person who runs this box can let others join")
		}
		maps.DeleteFunc(l.Joins, func(_ string, until time.Time) bool { return time.Now().After(until) })
		maps.DeleteFunc(l.Young, func(hash, _ string) bool { _, ok := l.Joins[hash]; return !ok })
		maps.DeleteFunc(l.Without, func(hash string, _ []string) bool { _, ok := l.Joins[hash]; return !ok })
		if len(l.Joins)+len(l.People) >= maxPeople {
			return errors.New("this box is full")
		}
		l.Joins[joinHash(code)] = time.Now().Add(joinLife).UTC()
		if len(without) > 0 {
			if l.Without == nil {
				l.Without = map[string][]string{}
			}
			l.Without[joinHash(code)] = without
		}
		if young {
			if l.Young == nil {
				l.Young = map[string]string{}
			}
			l.Young[joinHash(code)] = by
		}
		return nil
	})
}

// allowed checks a join code without using it up. The first person needs none.
func (h *House) allowed(code string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.list.People) == 0 {
		return nil
	}
	if until, ok := h.list.Joins[joinHash(code)]; !ok || time.Now().After(until) {
		return errors.New("ask the person who runs this box for a new join code")
	}
	return nil
}
