package homelink

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/bclml/yourbook/src/store"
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

// Unclaimed reports that nobody has used the code from Prepare yet.
func Unclaimed(dir string) bool {
	data, err := os.ReadFile(filepath.Join(dir, doorFile))
	var s doorState
	return err == nil && json.Unmarshal(data, &s) == nil && s.First != ""
}

// PrepareFiles is Prepare for a box that isn't here: the files go into what is
// written on its stick.
func PrepareFiles() (code string, files map[string][]byte, err error) {
	dir, err := os.MkdirTemp("", "yourbook")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(dir)
	if code, err = Prepare(dir); err != nil {
		return "", nil, err
	}
	files = map[string][]byte{}
	for _, name := range []string{doorFile, keyFile} {
		if files[name], err = os.ReadFile(filepath.Join(dir, name)); err != nil {
			return "", nil, err
		}
	}
	return code, files, nil
}
