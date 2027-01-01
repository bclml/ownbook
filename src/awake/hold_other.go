//go:build !windows && !darwin && (!linux || android)

package awake

import "context"

const can = false

func hold(context.Context) {}
