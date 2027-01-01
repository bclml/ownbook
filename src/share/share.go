// Package share defines the features a person can switch on or off per friend.
package share

import "fmt"

// Feature is something that can be shared with a friend independently.
type Feature string

const (
	Feed     Feature = "feed"
	Photos   Feature = "photos"
	Messages Feature = "messages"
	Groups   Feature = "groups"
	Calls    Feature = "calls"
	Watch    Feature = "watch"  // creators' videos
	Papers   Feature = "papers" // documents shared with them, one by one
	Shop     Feature = "shop"   // what this person sells
	Music    Feature = "music"  // playlists this person shares
	Search   Feature = "search" // web pages this person offers to friends
	// PhoneNumber shows a friend the real phone number. It is apart from Calls,
	// so that friends can call box to box without ever learning it.
	PhoneNumber Feature = "phone-id"

	// Hello lets friends' boxes tell each other their current internet address.
	// It carries nothing personal and is always on between friends.
	Hello Feature = "hello"
	// GroupVoice is the sound of groups' voice rooms. It goes with Groups.
	GroupVoice Feature = "group-voice"
	// Keep holds a copy of a friend's backup. Any friend may knock, and the box
	// only opens for those who were offered room.
	Keep Feature = "keep"
	// Home is for a person's own phone and computers, never for friends.
	Home Feature = "home"
)

// Each feature has its own port, because the network layer filters by port.
var ports = map[Feature]uint16{Hello: 4700, Feed: 4701, Photos: 4702, Messages: 4703, Groups: 4704, Calls: 4705, GroupVoice: 4706, Watch: 4707, Home: 4708, Keep: 4709, Papers: 4710, Shop: 4711, Music: 4712, Search: 4713, PhoneNumber: 4714}

// All lists every feature a person can switch, in display order.
func All() []Feature {
	return []Feature{Feed, Photos, Messages, Groups, Calls, Watch, Papers, Shop, Music, Search, PhoneNumber}
}

// Port is the overlay port a feature is served on.
func (f Feature) Port() (uint16, error) {
	p, ok := ports[f]
	if !ok {
		return 0, fmt.Errorf("unknown feature %q", string(f))
	}
	return p, nil
}

// Switches records which features are on. Anything absent is off.
type Switches map[Feature]bool

// Allows reports whether a friend may use a feature.
func (s Switches) Allows(f Feature) bool {
	return f == Hello || f == Keep || s[f] || f == GroupVoice && s[Groups]
}

// Clone returns an independent copy.
func (s Switches) Clone() Switches {
	out := make(Switches, len(s))
	for f, on := range s {
		out[f] = on
	}
	return out
}
