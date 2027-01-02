package main

import "testing"

func TestInstalledCodecs(t *testing.T) {
	if !verifyInstallCodecs() {
		t.Fatal("startup codec check failed")
	}
}
