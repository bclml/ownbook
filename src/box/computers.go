package box

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"

	"github.com/bclml/ownbook/src/backup"
)

// A pass lets one linked computer back up one person's files while nobody is
// looking at the page. It can add backups and do nothing else.

func passHash(pass string) string {
	sum := sha256.Sum256([]byte(pass))
	return hex.EncodeToString(sum[:])
}

// NewPass replaces a computer's pass.
func (b *Box) NewPass(device string) (string, error) {
	if device == "" {
		return "", errors.New("only for linked computers")
	}
	pass := rand.Text()
	return pass, b.change(func(s *settings) error {
		if s.Passes == nil {
			s.Passes = map[string]string{}
		}
		s.Passes[device] = passHash(pass)
		return nil
	})
}

// CheckPass reports whether a pass belongs to a computer.
func (b *Box) CheckPass(device, pass string) bool {
	b.mu.Lock()
	want, ok := b.settings.Passes[device]
	b.mu.Unlock()
	return ok && device != "" && subtle.ConstantTimeCompare([]byte(want), []byte(passHash(pass))) == 1
}

// Latest returns what a computer backed up last from a folder.
func (b *Box) Latest(device, source string) ([]backup.File, error) {
	store, err := b.mainStore()
	if err != nil {
		return nil, err
	}
	return store.Latest(device, source)
}

// PutPiece keeps a piece of a file that a computer is sending.
func (b *Box) PutPiece(ctx context.Context, data []byte) (backup.PieceID, bool, error) {
	store, err := b.mainStore()
	if err != nil {
		return "", false, err
	}
	return store.Put(ctx, data)
}

// AcceptBackup finishes a computer's backup. The caller vouches for its Device.
func (b *Box) AcceptBackup(snap backup.Snapshot) error {
	store, err := b.mainStore()
	if err != nil {
		return err
	}
	_, err = store.Accept(snap)
	return err
}

// Snapshot and Piece let a computer restore files to itself.
func (b *Box) Snapshot(id string) (backup.Snapshot, error) {
	store, err := b.mainStore()
	if err != nil {
		return backup.Snapshot{}, err
	}
	return store.Snapshot(id)
}

// Piece returns a piece of a stored file.
func (b *Box) Piece(id backup.PieceID) ([]byte, error) {
	store, err := b.mainStore()
	if err != nil {
		return nil, err
	}
	return store.Get(id)
}
