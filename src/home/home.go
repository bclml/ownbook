// Package home manages the folder on a computer that holds a person's identity.
package home

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/store"
)

// Home is a folder that holds, or will hold, an identity.
type Home struct {
	dir      string
	password string             // locks the identity when it is first saved
	id       *identity.Identity // set once unlocked
}

// At uses a folder, or the usual place when dir is empty.
func At(dir string) (Home, error) {
	if dir == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			return Home{}, err
		}
		dir = filepath.Join(config, "yourbook")
		// It was called Ownbook before. Whoever started then keeps that folder:
		// moving it while an older version runs could lose something.
		former := filepath.Join(config, "ownbook")
		if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
			if _, err := os.Stat(former); err == nil {
				dir = former
			}
		}
	}
	dir, err := filepath.Abs(dir)
	return Home{dir: dir}, err
}

// Path is the location of a file in the folder.
func (h Home) Path(name string) string { return filepath.Join(h.dir, name) }

func (h Home) keyFile() string { return h.Path("identity.key") }

// Ready reports whether an identity is here.
func (h Home) Ready() bool {
	_, err := os.Stat(h.keyFile())
	return err == nil || h.Protected()
}

// Identity loads the identity.
func (h Home) Identity() (*identity.Identity, error) {
	if h.id != nil {
		return h.id, nil
	}
	if h.Protected() {
		return nil, ErrLocked
	}
	data, err := os.ReadFile(h.keyFile())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("no identity in %s; run setup or recover first", h.dir)
	}
	if err != nil {
		return nil, err
	}
	return identity.ImportPrivate(data)
}

// save never replaces an identity that is already there.
func (h Home) save(id *identity.Identity, seed []byte) error {
	if h.Ready() {
		return fmt.Errorf("an identity already exists in %s", h.dir)
	}
	data, err := id.ExportPrivate()
	path := h.keyFile()
	if h.password != "" {
		data, err = seal(id, seed, h.password)
		path = h.lockedFile()
	}
	if err != nil {
		return err
	}
	if err := errors.Join(os.MkdirAll(h.dir, 0o700), h.notePublic(seed)); err != nil {
		return err
	}
	// In one step: half an identity would be worse than none.
	if err := store.Replace(path, data); err != nil {
		return fmt.Errorf("save identity: %w", err)
	}
	return nil
}

// Setup creates an identity and a backup store that the password opens. The
// identity on this computer is only locked too with WithPassword.
func (h Home) Setup(name, storeDir, password string) error {
	if err := CheckPassword(password); err != nil {
		return err
	}
	if h.Ready() {
		return fmt.Errorf("an identity already exists in %s", h.dir)
	}
	id, err := identity.New(name)
	if err != nil {
		return err
	}
	key, err := id.BackupKey()
	if err != nil {
		return err
	}
	to, err := backup.Create(storeDir, key)
	if err != nil {
		return err
	}
	seed := newSeed()
	sealed, err := seal(id, seed, password)
	if err != nil {
		return err
	}
	if err := to.SaveRecovery(sealed); err != nil {
		return err
	}
	return h.save(id, seed)
}

// Recover brings an identity back using a store and the password, along with
// the friends and messages saved there. Code is for backups from before the
// password opened them.
func (h Home) Recover(storeDir, password, code string) (*identity.Identity, error) {
	if h.Ready() {
		return nil, fmt.Errorf("an identity already exists in %s", h.dir)
	}
	id, seed, err := openRecovery(storeDir, password, code)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(h.dir, 0o700); err != nil {
		return nil, err
	}
	// The identity goes last: a home that has one is complete.
	h.id = id
	from, err := h.Open(storeDir)
	if err != nil {
		return nil, err
	}
	if err := h.unpack(from); err != nil {
		return nil, fmt.Errorf("bring back friends and messages: %w", err)
	}
	return id, h.save(id, seed)
}

// Open opens one of this person's stores.
func (h Home) Open(storeDir string) (*backup.Store, error) { return h.withKey(storeDir, backup.Open) }

// OpenOrCreate opens a store, or starts one in an empty folder.
func (h Home) OpenOrCreate(storeDir string) (*backup.Store, error) {
	if backup.Exists(storeDir) {
		return h.Open(storeDir)
	}
	return h.withKey(storeDir, backup.Create)
}

func (h Home) withKey(dir string, open func(string, []byte) (*backup.Store, error)) (*backup.Store, error) {
	id, err := h.Identity()
	if err != nil {
		return nil, err
	}
	key, err := id.BackupKey()
	if err != nil {
		return nil, err
	}
	return open(dir, key)
}
