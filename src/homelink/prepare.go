package homelink

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/bclml/ownbook/src/store"
)

// Prepare makes the first code for a box that has no screen of its own. The
// folder goes to that box, and the code stays with whoever will set it up.
// Only the code opens the box, and only for the first computer.
func Prepare(dir string) (string, error) {
	for _, name := range []string{doorFile, keyFile} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return "", errors.New("this was prepared already; use an empty folder")
		}
	}
	_, pin, err := certificate(dir)
	if err != nil {
		return "", err
	}
	// No addresses: the computer asks the home network for this key.
	c := code{Pin: pin, Token: rand.Text()}
	data, err := json.MarshalIndent(doorState{On: true, First: hashToken(c.Token)}, "", "  ")
	if err != nil {
		return "", err
	}
	return c.String(), store.Replace(filepath.Join(dir, doorFile), data)
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}
