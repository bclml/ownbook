//go:build !windows && !linux && !darwin

package meshcore

import (
	"errors"
	"io"
)

// Ports is empty, but a radio on the home network still works.
func Ports() []Port { return []Port{} }

func openSerial(string) (io.ReadWriteCloser, error) {
	return nil, errors.New("USB radios don't work on this kind of computer yet")
}
