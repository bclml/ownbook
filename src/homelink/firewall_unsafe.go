//go:build attacktest

package homelink

import "sync"

var walls sync.Map

// Wall makes boxes that listen on a port unreachable, as a firewall does. It is
// never in a real build.
func Wall(port uint16) { walls.Store(port, true) }

func init() { behindFirewall = func(port uint16) bool { _, on := walls.Load(port); return on } }
