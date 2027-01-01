//go:build attacktest

package tests

import (
	"context"

	"github.com/bclml/yourbook/src/groups"
)

type (
	ctx        = context.Context
	groupsView = groups.View
)
