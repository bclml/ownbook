package home

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/store"
)

// A stolen box may give its thief the identity key. So friends also learn the
// public half of a second key. Its private half is locked with the password, and
// only opened for this. Only that key can tell friends about a new identity.

const (
	publicFile = "replacement.pub" // the public half, in plain hex
	// BackFile marks someone who came back with their friends' help, until they
	// have made a new identity.
	backFile    = "came-back"
	seedFile    = "replacement.key" // the same, before version 0.1.6, with the private half in it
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

func publicOf(seed []byte) string {
	return hex.EncodeToString(ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey))
}

func newSeed() []byte {
	seed := make([]byte, ed25519.SeedSize)
	rand.Read(seed)
	return seed
}

func (h Home) notePublic(seed []byte) error {
	return store.Replace(h.Path(publicFile), []byte(publicOf(seed)))
}

// oldSeed is for a section from before version 0.1.6, whose key came from a
// printed code. Unless friends brought that back, there is a new one now.
// Friends who know the old key then need an invite if the identity is ever
// replaced.
func (h Home) oldSeed() ([]byte, error) {
	lock, err := h.plainLock()
	if err != nil {
		return nil, err
	}
	seed, err := lock.Read(h.Path(seedFile), seedLabel)
	if err != nil || len(seed) != ed25519.SeedSize {
		return newSeed(), nil
	}
	return seed, store.Replace(h.Path(backFile), nil)
}

// ReplacementKey opens the key with the password. Stores are backup folders,
// for a section that has no password on this computer.
func (h Home) ReplacementKey(password string, stores ...string) (ed25519.PrivateKey, error) {
	data, err := os.ReadFile(h.lockedFile())
	for _, dir := range stores {
		if errors.Is(err, fs.ErrNotExist) && dir != "" {
			data, err = backup.LoadRecovery(dir)
		}
	}
	if err != nil {
		return nil, err
	}
	_, seed, err := unseal(data, password)
	if err != nil {
		return nil, err
	}
	if seed == nil {
		return nil, errors.New("sign out and in again first")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// CameBack reports whether friends helped this person back in, so that someone
// else may have their old box.
func (h Home) CameBack() bool {
	for _, name := range []string{backFile, seedFile} {
		if _, err := os.Stat(h.Path(name)); err == nil {
			return true
		}
	}
	return false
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
	if err := store.Replace(h.Path(backFile), nil); err != nil {
		return err
	}
	return h.save(id, seed)
}

// Become changes the identity of an unlocked section to next, which must be
// made with identity.After. Seed is for its own replacement key.
func (h Home) Become(next *identity.Identity, seed []byte, password string) error {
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
	if len(seed) != ed25519.SeedSize { // begun before version 0.1.6
		seed = newSeed()
	}
	data, err := seal(next, seed, password)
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
	return h.AfterBecoming(publicOf(seed))
}

// AfterBecoming tidies up once the identity has changed.
func (h Home) AfterBecoming(public string) error {
	if err := store.Replace(h.Path(publicFile), []byte(public)); err != nil {
		return err
	}
	for _, name := range []string{backFile, seedFile} {
		if err := os.Remove(h.Path(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
