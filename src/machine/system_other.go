//go:build !linux

package machine

import "errors"

// ThisComputer works only on the Ownbook system, which is Linux.
func ThisComputer() (System, error) {
	return nil, errors.New("this works only on the Ownbook system")
}
