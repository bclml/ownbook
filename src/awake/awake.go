// Package awake keeps a computer from going to sleep while it is a box. A box
// that sleeps can't be reached, and misses its backups. The screen may still
// turn off, and a laptop may sleep when it runs on its battery.
package awake

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

const offFile = "may-sleep"

// Keeper holds the computer awake.
type Keeper struct {
	dir  string
	mu   sync.Mutex
	stop context.CancelFunc
}

// New starts keeping the computer awake, unless its owner said no before.
func New(dir string) *Keeper {
	k := &Keeper{dir: dir}
	if _, err := os.Stat(filepath.Join(dir, offFile)); errors.Is(err, fs.ErrNotExist) {
		k.hold(true)
	}
	return k
}

// Can reports whether this kind of computer is known here.
func (k *Keeper) Can() bool { return k != nil && can }

// On reports whether the computer is kept awake.
func (k *Keeper) On() bool {
	if k == nil {
		return false
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.stop != nil
}

func (k *Keeper) hold(on bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.stop != nil {
		k.stop()
		k.stop = nil
	}
	if on && can {
		var ctx context.Context
		ctx, k.stop = context.WithCancel(context.Background())
		go hold(ctx)
	}
}

// Set changes it, now and after a restart.
func (k *Keeper) Set(on bool) error {
	if !k.Can() {
		return errors.New("use this computer's own settings for that")
	}
	name := filepath.Join(k.dir, offFile)
	var err error
	if on {
		if err = os.Remove(name); errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
	} else {
		err = os.WriteFile(name, nil, 0o600)
	}
	if err == nil {
		k.hold(on)
	}
	return err
}

// Close lets the computer sleep again.
func (k *Keeper) Close() {
	if k != nil {
		k.hold(false)
	}
}
