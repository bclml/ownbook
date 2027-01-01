//go:build !windows

package main

import "errors"

func hideConsole() (hidden bool) { return false }

func showProblem(string) {}

func letOthersInFront() {}

func askYes(string) bool { return false }

func closeOther(string) error { return errors.New("this works only on Windows for now") }
