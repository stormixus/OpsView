package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The Windows runner checks that Inno Setup launches the updated UI.
func TestViewerSilentInstall(t *testing.T) {
	setup := os.Getenv("OPSVIEW_TEST_SETUP")
	if setup == "" {
		t.Skip("requires a Windows installer")
	}
	target := filepath.Join(os.Getenv("RUNNER_TEMP"), "OpsViewCheck", "opsview-viewer.exe")
	if _, err := os.Stat(target); err != nil {
		t.Fatal(err)
	}
	if err := viewerSetup(target, setup).Run(); err != nil {
		t.Fatal(err)
	}
}
