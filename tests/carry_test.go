//go:build attacktest

package tests

import (
	"slices"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/box"
)

// Neither home can ever be reached directly. Cleo is only Ann's friend, and her
// box carries what Ann and Bob say, if she allows that.
func TestFriendOfAFriendCarries(t *testing.T) {
	t.Parallel()
	service := addressService(t, 0)
	homes := []*starlinkHome{behindRouter(t, "ann", service), behindRouter(t, "bob", service)}
	for _, h := range homes {
		h.worst = true
		h.restart(t)
	}
	ann, bob := homes[0], homes[1]
	cleo, address := helperBox(t, "cleo")
	swapCodes(t, ann.Box, cleo)
	until(t, "a tested helper", func() bool {
		time.Sleep(time.Second)
		return slices.Equal(helpersIn(t, ann.Box), []string{address})
	})
	check(t, cleo.SetCarrying(box.Carrying{Strangers: true, Mbps: 50, GB: 10}))
	swapCodes(t, ann.Box, bob.Box)
	chat(t, ann.Box, bob.Box, "through cleo")
	chat(t, bob.Box, ann.Box, "and back")
	if cleo.Safety().Carried == 0 {
		t.Error("nothing was carried, so this tested something else")
	}
	if f := must(cleo.Friends()); len(f) != 1 || f[0].Name != "ann" {
		t.Error("carrying made a stranger Cleo's friend:", f)
	}
}
