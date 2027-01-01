//go:build !windows

package hotkey

// Works reports whether this system can tell. Mac and Linux keep keys from
// other programs, which is good. The page still sees the key while it is in
// front.
func Works() bool { return false }

// Held is only known on Windows.
func Held(string) bool { return false }
