//go:build !windows && !linux

package main

import (
	"context"
	"errors"
)

func runTray(context.Context, []string) error {
	return errors.New("the tray icon is not available on this system")
}
