package main

import (
	"testing"

	"github.com/danieljoos/wincred"
	"github.com/google/uuid"
)

func TestWindowsCredentialRoundtrip(t *testing.T) {
	service := storeService + ".test." + uuid.NewString()
	if data, err := readStore(service); err != nil || data != nil {
		t.Fatalf("new credential: %v", err)
	}
	t.Cleanup(func() {
		if c, err := wincred.GetGenericCredential(service); err == nil {
			if err := c.Delete(); err != nil {
				t.Error(err)
			}
		}
	})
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
