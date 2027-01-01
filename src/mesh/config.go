package mesh

import (
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"

	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/share"
	"go.yaml.in/yaml/v3"
)

type section = map[string]any

// friend is someone this node trusts, and what they may reach.
type friend struct {
	contact  identity.Contact
	switches share.Switches
	reach    Reach
	near     []string // see SetNear
	asker    bool     // see SetAsker
}

// peerRule matches one person: the address must be in their range AND the
// certificate must be signed by them. Checking both stops a friend from signing
// a certificate that claims another friend's address.
func peerRule(c identity.Contact, proto, port string) (section, error) {
	fp, err := c.Fingerprint()
	if err != nil {
		return nil, err
	}
	return section{"proto": proto, "port": port, "ca_sha": fp, "cidr": c.Range().String()}, nil
}

// render builds the whole Nebula configuration from the node's current state.
func (n *Node) render() (string, error) {
	authorities := []string{}
	trust := func(c identity.Contact) error {
		pem, err := c.PEM()
		authorities = append(authorities, strings.TrimSpace(pem))
		return err
	}
	if err := trust(n.Owner()); err != nil {
		return "", err
	}

	inbound, outbound := []section{}, []section{}
	// A person's other devices may reach their box's door, and nothing else.
	// Nobody reaches those devices.
	hosts := section{}
	box := n.Owner().DeviceAddress(1)
	home, err := share.Home.Port()
	if err != nil {
		return "", err
	}
	own, err := peerRule(n.Owner(), "tcp", fmt.Sprint(home))
	if err != nil {
		return "", err
	}
	if n.device.Address == box {
		inbound = append(inbound, own)
	} else {
		outbound = append(outbound, own)
		if len(n.ownBox) > 0 {
			hosts[box.String()] = n.ownBox
		}
	}
	for _, key := range slices.Sorted(maps.Keys(n.friends)) {
		f := n.friends[key]
		if err := trust(f.contact); err != nil {
			return "", err
		}
		out, err := peerRule(f.contact, "any", "any")
		if err != nil {
			return "", err
		}
		outbound = append(outbound, out)
		for _, feature := range append(share.All(), share.Hello, share.GroupVoice, share.Keep) {
			if !f.switches.Allows(feature) || f.asker && feature != share.Hello {
				continue
			}
			port, err := feature.Port()
			if err != nil {
				return "", err
			}
			in, err := peerRule(f.contact, "tcp", fmt.Sprint(port))
			if err != nil {
				return "", err
			}
			inbound = append(inbound, in)
		}
	}

	lighthouse := section{"interval": 10}
	relay := section{"use_relays": true}
	helpers := []string{}
	if r := n.opts.Via; r != nil {
		if err := trust(r.Contact); err != nil {
			return "", err
		}
		address := r.Contact.DeviceAddress(1).String()
		helpers = append(helpers, address)
		hosts[address] = []string{r.Endpoint}
	}
	for _, key := range slices.Sorted(maps.Keys(n.friends)) {
		f := n.friends[key]
		ways := slices.Clone(f.near)
		for _, e := range f.reach.Endpoints {
			if !slices.Contains(ways, e) {
				ways = append(ways, e)
			}
		}
		if len(ways) == 0 {
			continue
		}
		address := f.contact.DeviceAddress(1).String()
		hosts[address] = ways
		if f.reach.Helper {
			helpers = append(helpers, address)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(n.guests)) {
		if _, friend := n.friends[key]; friend {
			continue
		}
		g := n.guests[key]
		if err := trust(g.Contact); err != nil {
			return "", err
		}
		if g.Reach.Helper && len(g.Reach.Endpoints) > 0 {
			address := g.Contact.DeviceAddress(1).String()
			hosts[address] = g.Reach.Endpoints
			helpers = append(helpers, address)
		}
	}
	// A helper introduces others, so it does not use helpers itself.
	if n.opts.Helper {
		lighthouse["am_lighthouse"] = true
		relay["am_relay"] = true
	} else {
		lighthouse["hosts"] = helpers
		relay["relays"] = helpers
		if n.opts.RelayOnly {
			allow := func(ok bool) section { return section{"0.0.0.0/0": ok, "::/0": ok} }
			ranges := section{identity.Overlay.String(): allow(false)}
			for _, address := range helpers {
				ranges[address+"/128"] = allow(true)
			}
			lighthouse["remote_allow_ranges"] = ranges
		}
	}
	if n.opts.HomeOnly {
		lighthouse["remote_allow_list"] = section{
			"0.0.0.0/0": false, "10.0.0.0/8": true, "172.16.0.0/12": true, "192.168.0.0/16": true, "169.254.0.0/16": true, "127.0.0.0/8": true,
			"::/0": false, "fc00::/7": true, "fe80::/10": true, "::1/128": true,
		}
	}
	if len(n.opts.Advertise) > 0 {
		lighthouse["advertise_addrs"] = n.opts.Advertise
	}
	if n.opts.HideLocalAddresses {
		lighthouse["local_allow_list"] = section{"0.0.0.0/0": false, "::/0": false}
	}

	host, port, err := net.SplitHostPort(n.opts.Listen)
	if err != nil {
		return "", fmt.Errorf("listen address: %w", err)
	}
	out, err := yaml.Marshal(section{
		"pki": section{
			"ca":                 strings.Join(authorities, "\n") + "\n",
			"cert":               n.device.CertPEM,
			"key":                n.device.KeyPEM,
			"initiating_version": 2,
		},
		"listen":          section{"host": host, "port": port},
		"static_host_map": hosts,
		"lighthouse":      lighthouse,
		"relay":           relay,
		"punchy":          section{"punch": true, "respond": true},
		"firewall":        section{"inbound": inbound, "outbound": outbound},
	})
	return string(out), err
}
