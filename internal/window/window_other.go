//go:build !linux && !windows

package window

import (
	"context"
	"errors"
)

// Window is an open window.
type Window struct{}

// Available reports whether this computer can show the window.
func Available() bool { return false }

// Run shows the window until it is closed.
func Run(context.Context, Page) error { return errors.ErrUnsupported }

// Call runs the page's function name with a JSON value.
func (*Window) Call(name, json string) {}

// Present brings the window to the front.
func (*Window) Present(token string) {}

// Close closes the window.
func (*Window) Close() {}
