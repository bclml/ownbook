package servers

import (
	"errors"
	"strings"
)

// SignIn is how to sign in to a server at home.
type SignIn struct {
	Server   string `json:"server"` // name or address
	User     string `json:"user"`
	Password string `json:"password"`
}

// ErrByHand means the person signs in with their computer's own window.
var ErrByHand = errors.New("open the server in your computer's own file window and sign in there, then choose the folder here")

// Check makes sure that a server's name is only that, as it becomes part of an
// address.
func (s SignIn) Check() error {
	if s.Server == "" || len(s.Server) > 253 || strings.ContainsAny(s.Server, "/\\:*?\"<>|@ \x00\r\n\t") || strings.HasPrefix(s.Server, "-") || strings.Trim(s.Server, ".") == "" {
		return errors.New("write only the server's name or address, such as nas")
	}
	if len(s.User) > 256 || len(s.Password) > 256 || strings.ContainsAny(s.User+s.Password, "\x00\r\n") {
		return errors.New("check the name and password")
	}
	return nil
}

// ErrPassword means a server wants to know who is asking.
var ErrPassword = errors.New("this server needs a name and password")
