package main

import (
	"errors"

	"github.com/danieljoos/wincred"
)

func readStore(service string) ([]byte, error) {
	c, err := wincred.GetGenericCredential(service)
	if errors.Is(err, wincred.ErrElementNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return c.CredentialBlob, nil
}
func writeStore(service string, data []byte) error {
	c := wincred.NewGenericCredential(service)
	c.CredentialBlob = data
	c.UserName = "relay"
	c.Persist = wincred.PersistLocalMachine
	return c.Write()
}
