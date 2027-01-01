package home

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"unicode/utf8"

	"github.com/bclml/ownbook/src/backup"
	"github.com/bclml/ownbook/src/identity"
	"github.com/bclml/ownbook/src/recovery"
	"github.com/bclml/ownbook/src/store"
	"golang.org/x/crypto/argon2"
)

const (
	lockHeader = "OWNBOOK-PASSWORD-1\n"
	saltSize   = 16
	// Argon2id settings: about a tenth of a second, and 64 MB for every guess.
	lockTime, lockMemory, lockThreads = 3, 64 << 10, 4

	minPassword, maxPassword = 10, 1000
)

var (
	// ErrLocked means the identity needs its owner's password.
	ErrLocked = errors.New("this section is locked; its owner needs to sign in")
	// ErrPassword means the password does not open the identity.
	ErrPassword = errors.New("wrong password")
)

// CheckPassword explains what is wrong with a new password, if anything.
func CheckPassword(p string) error {
	if n := utf8.RuneCountInString(p); n < minPassword || len(p) > maxPassword {
		return fmt.Errorf("choose a password with at least %d characters; a few random words work well", minPassword)
	}
	return nil
}

func passwordCipher(password string, salt []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(argon2.IDKey([]byte(password), salt, lockTime, lockMemory, lockThreads, 32))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (h Home) lockedFile() string { return h.Path("identity.locked") }

// Protected reports whether the identity here is locked with a password.
func (h Home) Protected() bool {
	_, err := os.Stat(h.lockedFile())
	return err == nil
}

// WithPassword makes a home whose identity will be saved locked.
func (h Home) WithPassword(password string) Home {
	h.password = password
	return h
}

func seal(id *identity.Identity, password string) ([]byte, error) {
	secret, err := id.ExportPrivate()
	if err != nil {
		return nil, err
	}
	salt := make([]byte, saltSize)
	rand.Read(salt)
	lock, err := passwordCipher(password, salt)
	if err != nil {
		return nil, err
	}
	return lock.Seal(append([]byte(lockHeader), salt...), nil, secret, []byte(lockHeader)), nil
}

// Unlock returns a home that can use its identity.
func (h Home) Unlock(password string) (Home, error) {
	data, err := os.ReadFile(h.lockedFile())
	if err != nil {
		return h, err
	}
	rest, ok := bytes.CutPrefix(data, []byte(lockHeader))
	if !ok || len(rest) < saltSize {
		return h, errors.New("the locked identity is damaged")
	}
	if len(password) > maxPassword {
		return h, ErrPassword
	}
	lock, err := passwordCipher(password, rest[:saltSize])
	if err != nil {
		return h, err
	}
	secret, err := lock.Open(nil, nil, rest[saltSize:], []byte(lockHeader))
	if err != nil {
		return h, ErrPassword
	}
	h.id, err = identity.ImportPrivate(secret)
	return h, err
}

// SetPassword locks the identity with a new password. The home must be unlocked.
func (h Home) SetPassword(password string) error {
	if err := CheckPassword(password); err != nil {
		return err
	}
	id, err := h.Identity()
	if err != nil {
		return err
	}
	data, err := seal(id, password)
	if err != nil {
		return err
	}
	if err := store.Replace(h.lockedFile(), data); err != nil {
		return err
	}
	if err := os.Remove(h.keyFile()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// ResetPassword sets a new password using the printed code and a backup store.
func (h Home) ResetPassword(storeDir, typed, password, fingerprint string) error {
	id, err := openRecovery(storeDir, typed)
	if err != nil {
		return err
	}
	if got, err := id.Contact().Fingerprint(); err != nil || got != fingerprint {
		return errors.Join(err, errors.New("that backup belongs to someone else"))
	}
	h.id = id
	return h.SetPassword(password)
}

func openRecovery(storeDir, typed string) (*identity.Identity, error) {
	sealed, err := backup.LoadRecovery(storeDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s is not an Ownbook backup store", storeDir)
	}
	if err != nil {
		return nil, err
	}
	code, err := recovery.ParseCode(typed)
	if err != nil {
		return nil, err
	}
	secret, err := code.Open(sealed)
	if err != nil {
		return nil, err
	}
	return identity.ImportPrivate(secret)
}

// The files that, with the identity, make up a person's whole section.
const (
	SettingsFile = "settings.json"
	HistoryFile  = "history.log"
	GroupsFile   = "groups.log"
	DeskFile     = "desk.log"
	ShopFile     = "shop.log"
	MusicFile    = "music.log"
	PhoneFile    = "phone.json"
	PodcastFile  = "podcasts.json"
	GuestFile    = "guests.json"
	RadioFile    = "meshcore.json"
	DosFile      = "dos.json"
	SameFile     = "same-folder.json"
	PodcastDir   = "podcasts"
	// SignatureFile is the picture that people put under PDFs.
	SignatureFile = "signature"
	PhoneDir      = "voicemail"
	PagesFile     = "pages.log"
	PagesDir      = "pages" // copies of web pages
)

// Lock protects the files kept beside the identity.
func (h Home) plainLock() (store.Lock, error) {
	id, err := h.Identity()
	if err != nil {
		return store.Lock{}, err
	}
	key, err := id.SectionKey()
	// Files written before sections were locked are still readable until the
	// owner chooses a password.
	return store.Lock{Key: key, AcceptPlain: !h.Protected()}, err
}

// Pack puts the section's own files into a backup store, so that friends and
// messages come back along with the identity.
func (h Home) Pack(to *backup.Store) error {
	files := map[string][]byte{}
	for _, name := range sectionFiles {
		data, err := os.ReadFile(h.Path(name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		files[name] = data
	}
	return to.SaveSection(files)
}

// unpack never replaces files that are already here.
func (h Home) unpack(from *backup.Store) error {
	files, err := from.LoadSection()
	if errors.Is(err, fs.ErrNotExist) {
		return nil // made before sections were backed up
	}
	if err != nil {
		return err
	}
	for _, name := range sectionFiles {
		data, ok := files[name]
		if !ok {
			continue
		}
		have, err := os.ReadFile(h.Path(name))
		if err == nil && bytes.Equal(have, data) {
			continue // from a try that was interrupted
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s is already here", name)
		}
		if err := store.Replace(h.Path(name), data); err != nil {
			return err
		}
	}
	return nil
}

// Encrypt locks files written before sections were encrypted. It can be
// repeated safely if it was interrupted.
func (h Home) Encrypt() error {
	lock, err := h.Lock()
	if err != nil {
		return err
	}
	if err := lock.Encrypt(h.Path(SettingsFile), "ownbook settings"); err != nil {
		return err
	}
	return store.EncryptLog(h.Path(HistoryFile), lock)
}
