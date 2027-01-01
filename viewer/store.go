package main

import (
	"encoding/json"
	"errors"
	"strings"
)

const storeService = "com.opsview.viewer.BloodStore"

// An empty record deliberately prevents importing the old PIN again after Forget.
func loadLogin() (savedLogin, error) {
	data, err := readStore(storeService)
	if err != nil {
		return savedLogin{}, err
	}
	if data == nil {
		return previousLogin(), nil
	}
	var record savedLogin
	if err := json.Unmarshal(data, &record); err != nil {
		return savedLogin{}, err
	}
	if record != (savedLogin{}) && !record.valid() {
		return savedLogin{}, errors.New("invalid relay record")
	}
	return record, nil
}

func (s savedLogin) valid() bool {
	_, err := watchURL(s.Address)
	return err == nil && len(s.PIN) == 6 && strings.Trim(s.PIN, "0123456789") == ""
}
func (s savedLogin) save() error {
	if s != (savedLogin{}) && !s.valid() {
		return errors.New("invalid relay record")
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return writeStore(storeService, data)
}
