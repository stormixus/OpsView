package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Only operate on an isolated placeholder, never the installed application.
func TestViewerDMG(t *testing.T) {
	dmg := os.Getenv("OPSVIEW_TEST_DMG")
	if dmg == "" {
		t.Skip("requires a signed viewer image")
	}
	app := filepath.Join(t.TempDir(), "OpsView Test.app")
	if err := os.Mkdir(app, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(app, "old")
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	failed := errors.New("launch failed")
	if err := replaceViewer(app, dmg, func() error { return failed }); !errors.Is(err, failed) {
		t.Fatalf("rollback: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("previous app not restored")
	}
	if err := replaceViewer(app, dmg, func() error { _, err := os.Stat(filepath.Join(app, "Contents/MacOS/opsview-viewer")); return err }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("old app was not replaced")
	}
}
