//go:build !linux

package hardware

func hottest() int { return 0 }

func statusLight(bool) {}
