//go:build !darwin

package main

import (
	"context"

	"mycode-plugin-remote-view/internal/capture"
)

func installFixture(func(func()))                        {}
func controlCheck(context.Context, capture.Window) error { return capture.ErrUnsupported }

func controlPair(context.Context) error { return capture.ErrUnsupported }
