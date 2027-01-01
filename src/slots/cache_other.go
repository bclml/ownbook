//go:build !linux

package slots

import "os"

func dropCache(*os.File) {}
