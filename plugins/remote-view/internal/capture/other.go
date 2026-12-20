//go:build !darwin

package capture

import (
	"context"
	"time"
)

func Status() (bool, error)                           { return false, ErrUnsupported }
func Windows(context.Context, bool) ([]Window, error) { return nil, ErrUnsupported }
func run(context.Context, Window, time.Duration, func(Sample) error, StreamOptions) (Stats, error) {
	return Stats{}, ErrUnsupported
}

func RequestPermission()                               {}
func Trusted() bool                                    { return false }
func Snapshot(context.Context, Window) (*Frame, error) { return nil, ErrUnsupported }
func Press(context.Context, *Frame, float64, float64, func(func() error) error) error {
	return ErrUnsupported
}

func RequestAccessibility() {}

func Displays(context.Context) ([]Window, error) { return nil, ErrUnsupported }
func Perform(context.Context, *Frame, float64, float64, Action, func(func() error) error) (string, error) {
	return "", ErrUnsupported
}

func Unlocked() bool                                    { return false }
func Thumbnail(context.Context, Window) ([]byte, error) { return nil, ErrUnsupported }

func AppIcon(string, int32) string { return "" }
