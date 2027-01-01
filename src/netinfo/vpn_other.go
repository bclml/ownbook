//go:build !android

package netinfo

// VPN reports whether this computer is known to use a VPN. Only phones say so.
func VPN() bool { return false }
