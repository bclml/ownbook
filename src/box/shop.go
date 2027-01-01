package box

import (
	"path"
	"strings"

	"github.com/bclml/yourbook/src/home"
	"github.com/bclml/yourbook/src/shop"
)

// Shop is what this person sells and bought.
func (b *Box) Shop() *shop.Service { return b.shop }

func (b *Box) openShop() (err error) {
	b.shop, err = shop.Open(b.home.Path(home.ShopFile), b.lock, shop.Options{
		Node: b.node, Photo: b.forFriends, File: b.justAsItIs, Young: b.isYoung, Sign: b.sign,
	})
	return err
}

// PutListing adds something for sale, and notes what its download is called.
func (b *Box) PutListing(l shop.Listing) (shop.Listing, error) {
	l.FileName = ""
	if l.File != "" {
		i, _, err := b.item(l.File)
		if err != nil {
			return l, err
		}
		l.FileName = path.Base(strings.ReplaceAll(i.Name, `\`, "/"))
	}
	return b.shop.Put(l)
}
