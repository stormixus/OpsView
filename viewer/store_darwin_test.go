//go:build darwin && cgo

package main

import (
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/keybase/go-keychain"
)

func TestMacCredentialRoundtrip(t *testing.T) {
	if os.Getenv("OPSVIEW_TEST_KEYCHAIN") != "1" {
		t.Skip("requires unlocked login keychain")
	}
	service := storeService + ".test." + uuid.NewString()
	defer keychain.DeleteGenericPasswordItem(service, "relay")
	for _, value := range []string{"first", "replacement", "{}"} {
		if err := writeStore(service, []byte(value)); err != nil {
			t.Fatal(err)
		}
		got, err := readStore(service)
		if err != nil || string(got) != value {
			t.Fatalf("credential round trip failed: %v", err)
		}
	}
}
