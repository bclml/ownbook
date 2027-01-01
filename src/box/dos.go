package box

import (
	"net"

	"github.com/bclml/yourbook/src/dos"
	"github.com/bclml/yourbook/src/home"
)

// Dos keeps this person's computers that still run DOS.
func (b *Box) Dos() *dos.Service { return b.dos }

func (b *Box) openDos() (err error) {
	host, _, err := net.SplitHostPort(b.opts.Listen)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); ip == nil || ip.To4() == nil {
		host = "0.0.0.0"
	}
	b.dos, err = dos.Open(b.home.Path(home.DosFile), host, b.lock, dos.Keeper{Owner: b.owner.Name(), Store: b.mainStore, Open: b.justAsItIs})
	return err
}

// GiveDos sends something in the library to a DOS computer.
func (b *Box) GiveDos(computer, id string) error {
	i, _, err := b.item(id)
	if err != nil {
		return err
	}
	return b.dos.Give(computer, id, i.Name, i.Size)
}
