//go:build attacktest

package identity

import "net/netip"

// ForgeDevice signs a certificate for an arbitrary address, as a malicious
// friend running modified software could. It exists only in attack tests.
func (id *Identity) ForgeDevice(address netip.Addr) (Device, error) { return id.issue(address) }
