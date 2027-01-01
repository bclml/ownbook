package mesh

import (
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"

	"github.com/bclml/ownbook/src/identity"
	"github.com/bclml/ownbook/src/share"
	"go.yaml.in/yaml/v3"
)

type section = map[string]any

// friend is someone this node trusts, and what they may reach.
type friend struct {
	contact  identity.Contact
	switches share.Switches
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
	if err := trust(n.opts.Identity.Contact()); err != nil {
		return "", err
	}

	inbound, outbound := []section{}, []section{}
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
		for _, feature := range share.All() {
			if !f.switches[feature] {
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
	hosts := section{}
	if n.opts.Rendezvous {
		lighthouse["am_lighthouse"] = true
		relay["am_relay"] = true
	} else if r := n.opts.Via; r != nil {
		if err := trust(r.Contact); err != nil {
			return "", err
		}
		address := r.Contact.DeviceAddress(1).String()
		lighthouse["hosts"] = []string{address}
		relay["relays"] = []string{address}
		hosts[address] = []string{r.Endpoint}
		if n.opts.RelayOnly {
			allow := func(ok bool) section { return section{"0.0.0.0/0": ok, "::/0": ok} }
			lighthouse["remote_allow_ranges"] = section{
				identity.Overlay.String(): allow(false),
				address + "/128":          allow(true),
			}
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
