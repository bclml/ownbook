//go:build !windows

package tray

import "context"

// Show does nothing here: desktops don't agree on such icons.
func Show(context.Context, func(), func(), func()) {}
