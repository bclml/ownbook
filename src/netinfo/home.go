package netinfo

// AtHome is this computer's address on the home network, or "".
func AtHome() string {
	for _, p := range Addresses() {
		if a := p.Addr().Unmap(); a.Is4() && a.IsPrivate() {
			return a.String()
		}
	}
	return ""
}
