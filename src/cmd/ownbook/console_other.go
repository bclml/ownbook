//go:build !windows

package main

func hideConsole() (hidden bool) { return false }

func showProblem(string) {}

func letOthersInFront() {}
