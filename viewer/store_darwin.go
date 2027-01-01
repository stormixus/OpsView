//go:build darwin && cgo

package main

import "github.com/keybase/go-keychain"

func readStore(service string) ([]byte, error) {
	return keychain.GetGenericPassword(service, "relay", "OpsView Blood Store", "")
}

func writeStore(service string, data []byte) error {
	item := keychain.NewGenericPassword(service, "relay", "OpsView Blood Store", data, "")
	item.SetSynchronizable(keychain.SynchronizableNo)
	item.SetAccessible(keychain.AccessibleWhenUnlockedThisDeviceOnly)
	if err := keychain.AddItem(item); err != keychain.ErrorDuplicateItem {
		return err
	}
	q := keychain.NewItem()
	q.SetSecClass(keychain.SecClassGenericPassword)
	q.SetService(service)
	q.SetAccount("relay")
	update := keychain.NewItem()
	update.SetData(data)
	return keychain.UpdateItem(q, update)
}
