package box

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/bclml/yourbook/src/albums"
	"github.com/bclml/yourbook/src/invite"
	"github.com/bclml/yourbook/src/servers"
	"github.com/bclml/yourbook/src/share"
	"github.com/bclml/yourbook/src/store"
)

// settings is what the box remembers between runs, apart from its history.
type settings struct {
	Backup     BackupPlan            `json:"backup"`
	Last       BackupResult          `json:"last"`
	Moving     string                `json:"moving,omitempty"`   // where the backup goes, see moving.go
	Leftover   string                `json:"leftover,omitempty"` // an old backup folder to remove
	Servers    []Server              `json:"servers,omitempty"`
	Helper     bool                  `json:"helper"`
	Friends    map[string]*friend    `json:"friends"`           // by fingerprint
	Invites    map[string]openInvite `json:"invites"`           // by token
	Passes     map[string]string     `json:"passes,omitempty"`  // hashes, by linked computer
	Devices    map[string]uint16     `json:"devices,omitempty"` // numbers of linked devices, see away.go
	Carrying   Carrying              `json:"carrying"`
	Carried    carriedBytes          `json:"carried"`
	Collectors map[string]collector  `json:"collectors,omitempty"` // by label, see hold.go
	Albums     []albums.Key          `json:"albums,omitempty"`     // shared with others on this box
	SignIns    []servers.SignIn      `json:"signIns,omitempty"`
	Router     bool                  `json:"router,omitempty"`
	HomeOnly   bool                  `json:"homeOnly,omitempty"`
	Keeping    map[string]keeping    `json:"keeping,omitempty"` // by friend
	KeptBy     keptBy                `json:"keptBy"`
	CopyAt     copyAt                `json:"copyAt,omitzero"` // the helper with the second copy, see team.go
	Care       Care                  `json:"care"`
	NoHolding  bool                  `json:"noHolding,omitempty"`
	Trusted    trusted               `json:"trusted"`
	Rescue     rescue                `json:"rescue,omitzero"`   // who helps with a forgotten password
	Rescues    map[string]rescueFor  `json:"rescues,omitempty"` // whom this person helps, see rescue.go
	Replacing  *replacing            `json:"replacing,omitempty"`
	Asking     map[string]*friend    `json:"asking,omitempty"` // wait for an adult, by fingerprint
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
	Replace  string         `json:"replace,omitempty"` // key that may replace their identity, see replace.go
	Untold   bool           `json:"untold,omitempty"`  // doesn't know this person's new identity
	Secret   string         `json:"secret,omitempty"`  // known only to the two friends
	Located  time.Time      `json:"located"`           // by the friend's clock, when they reported their address
}

type openInvite struct {
	Expires  time.Time      `json:"expires"`
	Switches share.Switches `json:"switches"`
}

const settingsLabel = "ownbook settings"

func loadSettings(path string, lock store.Lock) (*settings, error) {
	s := &settings{}
	data, err := lock.Read(path, settingsLabel)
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

func (s *settings) save(path string, lock store.Lock) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return lock.Write(path, settingsLabel, data)
}
