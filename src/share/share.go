// Package share defines the features a person can switch on or off per friend.
package share

import "fmt"

// Feature is something that can be shared with a friend independently.
type Feature string

const (
	Feed     Feature = "feed"
	Photos   Feature = "photos"
	Messages Feature = "messages"
)

// Each feature has its own port, because the network layer filters by port.
var ports = map[Feature]uint16{Feed: 4701, Photos: 4702, Messages: 4703}

// All lists every feature in display order.
func All() []Feature { return []Feature{Feed, Photos, Messages} }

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

// Clone returns an independent copy.
func (s Switches) Clone() Switches {
	out := make(Switches, len(s))
	for f, on := range s {
		out[f] = on
	}
	return out
}
