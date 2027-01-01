// Package hotkey tells whether the one key a person chose for talking is held
// down, also while a game is on screen.
//
// It asks the system about that key only, and only while the person is in a
// call and wants it. It doesn't see what is typed.
package hotkey

// Keys are the ones to choose from, by the names that browsers use.
var Keys = []string{"Mouse4", "Mouse5", "CapsLock", "ControlLeft", "ControlRight", "AltLeft", "ShiftLeft", "Backquote", "KeyV", "KeyT", "F8", "F9"}
