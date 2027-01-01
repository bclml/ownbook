package netinfo

// VPN reports whether the phone sends its traffic through a VPN.
func VPN() bool { return len(lines("vpn")) > 0 }
