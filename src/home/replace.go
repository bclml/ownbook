package home

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/bclml/ownbook/src/identity"
	"github.com/bclml/ownbook/src/recovery"
	"github.com/bclml/ownbook/src/store"
)

// A stolen box may give its thief the identity key. So friends also learn the
// public half of a second key, whose private half comes from the printed code
// and is never kept here. Only that key can tell friends about a new identity.

const (
	publicFile  = "replacement.pub" // the public half, in plain hex
	seedFile    = "replacement.key" // the private half, after a recovery with friends until it is used
	renamesFile = "renames.json"    // people whose identity was replaced
	seedLabel   = "ownbook replacement key"
	renameLabel = "ownbook renames"
	// FriendsLabel is for the copy of the friend list that trusted friends keep.
	FriendsLabel = "ownbook friends copy"
)

// sectionFiles are packed into backups, besides the identity.
var sectionFiles = []string{SettingsFile, HistoryFile, GroupsFile, DeskFile, ShopFile, MusicFile, PagesFile, PhoneFile, PodcastFile, RadioFile, SignatureFile, DosFile, SameFile, renamesFile, publicFile}

// Rename is a person whose fingerprint changed.
type Rename struct {
	Old string `json:"old"`
	New string `json:"new"`
	Own bool   `json:"own,omitempty"` // this section's owner
}

func (h Home) renames(lock store.Lock) ([]Rename, error) {
	data, err := lock.Read(h.Path(renamesFile), renameLabel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var out []Rename
	if err == nil {
		err = json.Unmarshal(data, &out)
	}
	return out, err
}

// AddRename makes everything stored about someone count for their new identity
// from the next start.
func (h Home) AddRename(r Rename) error {
	lock, err := h.plainLock()
	if err != nil {
		return err
	}
	all, err := h.renames(lock)
	if err != nil {
		return err
	}
	data, err := json.Marshal(append(all, r))
	if err != nil {
		return err
	}
	return lock.Write(h.Path(renamesFile), renameLabel, data)
}

// Lock returns the key for this section's own files.
func (h Home) Lock() (store.Lock, error) {
	lock, err := h.plainLock()
	if err != nil {
		return lock, err
	}
	id, err := h.Identity()
	if err != nil {
		return lock, err
	}
	me, err := id.Contact().Fingerprint()
	if err != nil {
		return lock, err
	}
	all, err := h.renames(lock)
	for _, r := range all {
		// If power went before the new identity was saved, the old one stays.
		if !r.Own || r.New == me {
			lock.Renames = append(lock.Renames, [2]string{r.Old, r.New})
		}
	}
	return lock, err
}

// ReplacementPublic is what friends are told, or empty if it isn't known yet.
func (h Home) ReplacementPublic() string {
	data, _ := os.ReadFile(h.Path(publicFile))
	return strings.TrimSpace(string(data))
}

func publicOf(code recovery.Code) (ed25519.PrivateKey, string, error) {
	seed, err := code.ReplacementSeed()
	if err != nil {
		return nil, "", err
	}
	key := ed25519.NewKeyFromSeed(seed)
	return key, hex.EncodeToString(key.Public().(ed25519.PublicKey)), nil
}

// noteCode remembers the public half of a code that is known to be right.
func (h Home) noteCode(code recovery.Code) error {
	_, public, err := publicOf(code)
	if err != nil {
		return err
	}
	return store.Replace(h.Path(publicFile), []byte(public))
}

// ReplacementKey checks the printed code and returns the key it holds. After a
// recovery with friends no code is needed.
func (h Home) ReplacementKey(typed string, stores ...string) (ed25519.PrivateKey, error) {
	if strings.TrimSpace(typed) == "" {
		lock, err := h.plainLock()
		if err != nil {
			return nil, err
		}
		seed, err := lock.Read(h.Path(seedFile), seedLabel)
		if err != nil || len(seed) != ed25519.SeedSize {
			return nil, errors.New("type your recovery code")
		}
		return ed25519.NewKeyFromSeed(seed), nil
	}
	code, err := recovery.ParseCode(typed)
	if err != nil {
		return nil, err
	}
	key, public, err := publicOf(code)
	if err != nil {
		return nil, err
	}
	if known := h.ReplacementPublic(); known != "" {
		if known != public {
			return nil, recovery.ErrCannotOpen
		}
		return key, nil
	}
	// Set up before this existed: the code is right if it opens the backup.
	for _, dir := range stores {
		if dir == "" {
			continue
		}
		if _, err = openRecovery(dir, typed); err == nil {
			return key, h.noteCode(code)
		}
	}
	return nil, errors.Join(err, errors.New("connect your backup drive, so the code can be checked"))
}

// HasReplacementKey reports whether the key is here, after a recovery with friends.
func (h Home) HasReplacementKey() bool {
	_, err := os.Stat(h.Path(seedFile))
	return err == nil
}

// RecoverWith brings back an identity that friends helped to unlock. Files are
// read from storeDir if there is one. Otherwise the newest copy of the friend
// list is used.
func (h Home) RecoverWith(id *identity.Identity, seed []byte, storeDir string, friendLists [][]byte) error {
	if h.Ready() {
		return fmt.Errorf("an identity already exists in %s", h.dir)
	}
	if len(seed) != ed25519.SeedSize {
		return errors.New("the friends' copy is damaged")
	}
	if err := os.MkdirAll(h.dir, 0o700); err != nil {
		return err
	}
	h.id = id
	if storeDir != "" {
		from, err := h.Open(storeDir)
		if err != nil {
			return err
		}
		if err := h.unpack(from); err != nil {
			return fmt.Errorf("bring back friends and messages: %w", err)
		}
	}
	lock, err := h.plainLock()
	if err != nil {
		return err
	}
	if _, err := os.Stat(h.Path(SettingsFile)); errors.Is(err, fs.ErrNotExist) {
		var newest []byte
		best := ""
		for _, sealed := range friendLists {
			plain, err := lock.Open(FriendsLabel, sealed)
			var when struct {
				Saved string `json:"saved"` // sorts by time
			}
			if err == nil && json.Unmarshal(plain, &when) == nil && when.Saved >= best {
				newest, best = plain, when.Saved
			}
		}
		if newest != nil {
			if err := lock.Write(h.Path(SettingsFile), "ownbook settings", newest); err != nil {
				return err
			}
		}
	}
	key := ed25519.NewKeyFromSeed(seed)
	if err := store.Replace(h.Path(publicFile), []byte(hex.EncodeToString(key.Public().(ed25519.PublicKey)))); err != nil {
		return err
	}
	if err := lock.Write(h.Path(seedFile), seedLabel, seed); err != nil {
		return err
	}
	return h.save(id)
}

// Become changes the identity of an unlocked section to next, which must be
// made with identity.After. Code is the new printed code.
func (h Home) Become(next *identity.Identity, password, public string) error {
	old, err := h.Identity()
	if err != nil {
		return err
	}
	from, err := old.Contact().Fingerprint()
	if err != nil {
		return err
	}
	to, err := next.Contact().Fingerprint()
	if err != nil {
		return err
	}
	data, err := seal(next, password)
	if err != nil {
		return err
	}
	if err := h.AddRename(Rename{Old: from, New: to, Own: true}); err != nil {
		return err
	}
	// This is the moment that counts. What follows can be repeated.
	if err := store.Replace(h.lockedFile(), data); err != nil {
		return err
	}
	return h.AfterBecoming(public)
}

// AfterBecoming tidies up once the identity has changed.
func (h Home) AfterBecoming(public string) error {
	if err := store.Replace(h.Path(publicFile), []byte(public)); err != nil {
		return err
	}
	if err := os.Remove(h.Path(seedFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
