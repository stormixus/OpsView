//go:build !windows && (!darwin || !cgo)

package main

import "errors"

func readStore(string) ([]byte, error) { return nil, nil }
func writeStore(string, []byte) error  { return errors.New("credential storage unavailable") }
