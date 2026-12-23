//go:build !linux

package main

import "errors"

// canShow is false: on Windows a click on a notification does nothing yet
// (ISSUES.md #22).
const canShow = false

func showFiles([]string, string) error { return errors.ErrUnsupported }
func openPath(string, string) error    { return errors.ErrUnsupported }
func showLog(string) error             { return errors.ErrUnsupported }
