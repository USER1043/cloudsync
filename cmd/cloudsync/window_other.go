//go:build !linux && !windows

package main

import (
	"context"
	"errors"
)

func canWindow() bool { return false }

func windowIsOpen(placement) bool { return false }

func openWindow(string) error { return errors.ErrUnsupported }
func activationToken() string { return "" }

func onlyWindow(context.Context, placement, string, chan<- string, func()) (bool, error) {
	return false, errors.ErrUnsupported
}
