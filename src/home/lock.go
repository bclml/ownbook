package home

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/recovery"
	"github.com/bclml/yourbook/src/store"
	"golang.org/x/crypto/argon2"
)

const (
	lockHeader    = "OWNBOOK-PASSWORD-2\n"
	oldLockHeader = "OWNBOOK-PASSWORD-1\n" // only the identity
	saltSize      = 16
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

// secrets is what the password locks. The same locked file goes along with every
// backup, so a backup folder and the password bring everything back.
type secrets struct {
	Identity []byte `json:"identity"`
	Seed     []byte `json:"seed"` // of the key that may replace the identity, see replace.go
}

func seal(id *identity.Identity, seed []byte, password string) ([]byte, error) {
	secret, err := id.ExportPrivate()
	if err != nil {
		return nil, err
	}
	plain, err := json.Marshal(secrets{secret, seed})
	if err != nil {
		return nil, err
	}
	salt := make([]byte, saltSize)
	rand.Read(salt)
	lock, err := passwordCipher(password, salt)
	if err != nil {
		return nil, err
	}
	return lock.Seal(append([]byte(lockHeader), salt...), nil, plain, []byte(lockHeader)), nil
}

// unseal opens what seal made. Files from before version 0.1.6 have no seed.
func unseal(data []byte, password string) (*identity.Identity, []byte, error) {
	header := lockHeader
	rest, ok := bytes.CutPrefix(data, []byte(header))
	if !ok {
		header = oldLockHeader
		rest, ok = bytes.CutPrefix(data, []byte(header))
	}
	if !ok || len(rest) < saltSize {
		return nil, nil, errors.New("the locked identity is damaged")
	}
	if len(password) > maxPassword {
		return nil, nil, ErrPassword
	}
	lock, err := passwordCipher(password, rest[:saltSize])
	if err != nil {
		return nil, nil, err
	}
	plain, err := lock.Open(nil, nil, rest[saltSize:], []byte(header))
	if err != nil {
		return nil, nil, ErrPassword
	}
	s := secrets{Identity: plain}
	if header == lockHeader {
		s = secrets{}
		if err := json.Unmarshal(plain, &s); err != nil || len(s.Seed) != ed25519.SeedSize {
			return nil, nil, errors.New("the locked identity is damaged")
		}
	}
	id, err := identity.ImportPrivate(s.Identity)
	return id, s.Seed, err
}

// Unlock returns a home that can use its identity.
func (h Home) Unlock(password string) (Home, error) {
	data, err := os.ReadFile(h.lockedFile())
	if err != nil {
		return h, err
	}
	id, seed, err := unseal(data, password)
	if err != nil {
		return h, err
	}
	h.id = id
	if seed == nil {
		// From before the password replaced the printed recovery code.
		err = h.lockAgain(nil, password)
	}
	return h, err
}

// SetPassword locks the identity with a new password. The home must be
// unlocked. Old is the password until now, or empty if there was none.
func (h Home) SetPassword(old, password string) error {
	if err := CheckPassword(password); err != nil {
		return err
	}
	var seed []byte
	if data, err := os.ReadFile(h.lockedFile()); err == nil {
		if _, seed, err = unseal(data, old); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return h.lockAgain(seed, password)
}

// ResetPassword is for someone whose friends or family helped: they bring what
// the forgotten password kept locked.
func (h Home) ResetPassword(id *identity.Identity, seed []byte, password string) error {
	if err := CheckPassword(password); err != nil {
		return err
	}
	if !h.Protected() || len(seed) != ed25519.SeedSize {
		return errors.New("this can't be reset here")
	}
	h.id = id
	return h.lockAgain(seed, password)
}

// lockAgain writes the locked file. Without a seed it makes one.
func (h Home) lockAgain(seed []byte, password string) error {
	id, err := h.Identity()
	if err != nil {
		return err
	}
	if seed == nil {
		if seed, err = h.oldSeed(); err != nil {
			return err
		}
	}
	// The public half goes first. If this is interrupted, it all happens again.
	if err := h.notePublic(seed); err != nil {
		return err
	}
	data, err := seal(id, seed, password)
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

// ErrOldBackup is for a backup from before the password opened it.
var ErrOldBackup = errors.New("this backup is from an older YourBook: open \"My backup is older\" and type its recovery code too")

// openRecovery opens the identity in a backup folder. Code is only for backups
// made before version 0.1.6.
func openRecovery(storeDir, password, code string) (*identity.Identity, []byte, error) {
	sealed, err := backup.LoadRecovery(storeDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fmt.Errorf("%s is not a YourBook backup store", storeDir)
	}
	if err != nil {
		return nil, nil, err
	}
	if !recovery.Coded(sealed) {
		return unseal(sealed, password)
	}
	if strings.TrimSpace(code) == "" {
		return nil, nil, ErrOldBackup
	}
	old, err := recovery.ParseCode(code)
	if err != nil {
		return nil, nil, err
	}
	secret, err := old.Open(sealed)
	if err != nil {
		return nil, nil, err
	}
	seed, err := old.ReplacementSeed()
	if err != nil {
		return nil, nil, err
	}
	id, err := identity.ImportPrivate(secret)
	return id, seed, err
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
	return errors.Join(to.SaveSection(files), h.SaveLocked(to))
}

// SaveLocked puts the locked identity into a backup store. That way the newest
// password opens it.
func (h Home) SaveLocked(to *backup.Store) error {
	data, err := os.ReadFile(h.lockedFile())
	if errors.Is(err, fs.ErrNotExist) {
		return nil // used from the command line, without a password of its own
	}
	if err != nil {
		return err
	}
	if have, err := backup.LoadRecovery(to.Dir()); err == nil && bytes.Equal(have, data) {
		return nil
	}
	return to.SaveRecovery(data)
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
