//go:build !windows

package main

import "os"

func mediaPipe() (*os.File, *os.File, error) { return os.Pipe() }
