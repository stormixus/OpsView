package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

func installViewer(exe, dmg string) error {
	defer os.Remove(dmg)
	app := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	if !strings.HasSuffix(app, ".app") || exe != filepath.Join(app, "Contents/MacOS/opsview-viewer") {
		return errors.New("run the installed OpsView app")
	}
	return replaceViewer(app, dmg, func() error { return exec.Command("/usr/bin/open", "-n", app).Run() })
}

func replaceViewer(app, dmg string, relaunch func() error) error {
	mount, err := os.MkdirTemp("", "opsview-image-*")
	if err != nil {
		return err
	}
	defer os.Remove(mount)
	if err = exec.Command("/usr/bin/hdiutil", "attach", "-readonly", "-nobrowse", "-mountpoint", mount, dmg).Run(); err != nil {
		return err
	}
	defer exec.Command("/usr/bin/hdiutil", "detach", mount).Run()
	// Stage on the destination volume so an interrupted copy cannot damage the running app.
	stage, err := os.MkdirTemp(filepath.Dir(app), ".opsview-update-*")
	if err != nil {
		return err
	}
	defer func() {
		if stage != "" {
			os.RemoveAll(stage)
		}
	}()
	next := filepath.Join(stage, "opsview-viewer.app")
	if err = exec.Command("/usr/bin/ditto", filepath.Join(mount, "opsview-viewer.app"), next).Run(); err != nil {
		return err
	}
	if err = exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", "-R=identifier \"com.opsview.viewer\" and anchor apple generic", next).Run(); err != nil {
		return err
	}
	if err = unix.RenamexNp(next, app, unix.RENAME_SWAP); err != nil {
		return err
	}
	if err = relaunch(); err != nil {
		if restore := unix.RenamexNp(next, app, unix.RENAME_SWAP); restore != nil {
			stage = "" // retain the old bundle if the volume refused the swap back
			return errors.Join(err, restore)
		}
	}
	return err
}
