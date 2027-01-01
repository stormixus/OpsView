package main

import (
	"os/exec"
	"path/filepath"
)

func installViewer(exe, setup string) error {
	return viewerSetup(exe, setup).Start()
}
func viewerSetup(exe, setup string) *exec.Cmd {
	return exec.Command(setup, "/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/OPSVIEWUPDATE=1", "/DIR="+filepath.Dir(exe))
}
