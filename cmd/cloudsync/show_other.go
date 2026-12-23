//go:build !linux && !windows

package main

import "errors"

const (
	canShow    = false
	hasButtons = false
)

func canAsk() bool { return false }

func showFiles([]string, string) error { return errors.ErrUnsupported }
func openPath(string, string) error    { return errors.ErrUnsupported }
func showLog(string) error             { return errors.ErrUnsupported }
