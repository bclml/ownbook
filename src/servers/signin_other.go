//go:build !windows

package servers

// Connect is left to the system's own file window elsewhere. It asks for the
// password itself and can keep it safely.
func (s SignIn) Connect() error {
	if err := s.Check(); err != nil {
		return err
	}
	return ErrByHand
}

// Shares is only known on Windows.
func Shares(server string) ([]string, error) {
	if err := (SignIn{Server: server}).Check(); err != nil {
		return nil, err
	}
	return nil, ErrByHand
}
