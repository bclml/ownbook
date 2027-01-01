//go:build !windows

package startup

import "errors"

var errOnlyWindows = errors.New("this works only on Windows for now")

// CanInstall reports whether YourBook can become a program of this computer.
func CanInstall() bool { return false }

// State is how the program that runs compares to the installed one.
func State() (installed, same bool) { return false, false }

// InstallProgram installs YourBook with its icons.
func InstallProgram() (string, error) { return "", errOnlyWindows }

// Uninstall takes the program away.
func Uninstall() error { return errOnlyWindows }

// ChooseBrowser opens the place where a person chooses their browser.
func ChooseBrowser() error { return errOnlyWindows }

// Former reports whether the program is installed under its old name.
func Former() bool { return false }

// Installed reports whether this program is the installed one.
func Installed() bool { return false }
