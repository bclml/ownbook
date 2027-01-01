package box

import (
	"errors"
	"slices"
	"strings"

	"github.com/bclml/yourbook/src/servers"
)

// SignInTo signs this computer in to a server at home and remembers how, locked
// with everything else of this person.
func (b *Box) SignInTo(in servers.SignIn) ([]string, error) {
	if err := in.Connect(); err != nil {
		return nil, err
	}
	if err := b.change(func(s *settings) error {
		s.SignIns = slices.DeleteFunc(slices.Clone(s.SignIns), func(o servers.SignIn) bool { return strings.EqualFold(o.Server, in.Server) })
		if len(s.SignIns) >= maxServers {
			return errors.New("that is too many servers")
		}
		s.SignIns = append(s.SignIns, in)
		return nil
	}); err != nil {
		return nil, err
	}
	b.LookAgain()
	return servers.Shares(in.Server)
}

// reconnect signs in again before a server is read, as the computer forgets it
// when it restarts.
func (b *Box) reconnect(folder string) {
	b.mu.Lock()
	known := slices.Clone(b.settings.SignIns)
	b.mu.Unlock()
	for _, s := range known {
		if strings.HasPrefix(strings.ToLower(folder), `\\`+strings.ToLower(s.Server)+`\`) {
			if err := s.Connect(); err != nil {
				b.log.Debug("could not sign in to a server", "error", err)
			}
		}
	}
}
