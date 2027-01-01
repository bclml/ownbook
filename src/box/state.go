package box

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/bclml/ownbook/src/invite"
	"github.com/bclml/ownbook/src/share"
)

// settings is what the box remembers between runs, apart from its history.
type settings struct {
	Backup  BackupPlan            `json:"backup"`
	Last    BackupResult          `json:"last"`
	Helper  bool                  `json:"helper"`
	Friends map[string]*friend    `json:"friends"` // by fingerprint
	Invites map[string]openInvite `json:"invites"` // by token
}

// BackupPlan says what to back up, where to, and how often.
type BackupPlan struct {
	Store   string   `json:"store"`
	Second  string   `json:"second"`
	Folders []string `json:"folders"`
	Hours   int      `json:"hours"` // 0 means only when asked
}

// BackupResult describes the most recent backup.
type BackupResult struct {
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	Files    int       `json:"files"`
	Problems []string  `json:"problems"`
	// SecondCopy is when the second copy was last brought fully up to date.
	SecondCopy time.Time `json:"secondCopy"`
}

type friend struct {
	Card     invite.Card    `json:"card"`
	Switches share.Switches `json:"switches"`
	Seen     time.Time      `json:"seen"`
	Secret   string         `json:"secret,omitempty"` // known only to the two friends
	Located  time.Time      `json:"located"`          // by the friend's clock, when they reported their address
}

type openInvite struct {
	Expires  time.Time      `json:"expires"`
	Switches share.Switches `json:"switches"`
}

func loadSettings(path string) (*settings, error) {
	s := &settings{}
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, s)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read settings: %w", err)
	}
	if s.Friends == nil {
		s.Friends = map[string]*friend{}
	}
	if s.Invites == nil {
		s.Invites = map[string]openInvite{}
	}
	return s, nil
}

// save replaces the settings file in one step, so a power cut leaves either
// the old settings or the new ones.
func (s *settings) save(path string) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path+".new", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}
