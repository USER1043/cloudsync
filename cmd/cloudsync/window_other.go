//go:build !linux

package main

import (
	"context"
	"errors"
)

// canWindow is false: the window is Linux only so far (ISSUES.md #24).
func canWindow() bool { return false }

func openWindow(string) error { return errors.ErrUnsupported }
func activationToken() string { return "" }

func onlyWindow(context.Context, placement, string, chan<- string) (bool, error) {
	return false, errors.ErrUnsupported
}
