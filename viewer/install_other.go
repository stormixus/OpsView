//go:build !windows && !darwin

package main

import "errors"

func installViewer(exe, setup string) error { return errors.New("unsupported installer") }
