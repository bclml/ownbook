//go:build !windows

package store

import "os"

// Peek opens someone's file to read it, without getting in their way.
func Peek(path string) (*os.File, error) { return os.Open(path) }
