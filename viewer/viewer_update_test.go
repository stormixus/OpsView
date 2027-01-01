package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestViewerCompactRestart(t *testing.T) {
	dir := t.TempDir()
	if compactEnabled(dir) {
		t.Fatal("unexpected initial immersive mode")
	}
	for _, enabled := range []bool{true, true, false, false, true} {
		if err := saveCompact(dir, enabled); err != nil {
			t.Fatal(err)
		}
		if compactEnabled(filepath.Clean(dir)) != enabled {
			t.Fatal("did not survive reload")
		}
	}
	if err := saveCompact(filepath.Join(dir, "missing"), true); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
func TestViewerUpdateSelection(t *testing.T) {
	name := "opsview-viewer-" + platformSuffix()
	for _, tt := range []struct {
		from, to string
		want     bool
	}{
		{"v0.18.9", "v0.18.10", true}, {"v0.18.10", "v0.18.9", false}, {"v0.18.10", "v0.18.10", false}, {"dev", "v0.18.10", false}, {"v0.18.9", "v0.18.11-beta", false}, {"v0.18.10-rc1", "v0.18.10", true}} {
		r := viewerRelease{TagName: tt.to}
		link := "https://github.com/stormixus/OpsView/releases/download/" + tt.to + "/" + name
		r.Assets = []viewerAsset{{Name: name + ".sig", BrowserDownloadURL: link + ".sig"}, {Name: "other-" + name, BrowserDownloadURL: link}, {Name: name, BrowserDownloadURL: link}}
		info := r.update(tt.from)
		if info.Available != tt.want || tt.want && info.DownloadURL != link {
			t.Fatalf("%+v => %+v", tt, info)
		}
		r.Assets = r.Assets[1:]
		if r.update(tt.from).Available {
			t.Fatal("missing signature")
		}
	}
}
