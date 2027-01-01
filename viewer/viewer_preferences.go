package main

import (
	"context"
	"os"
	"path/filepath"
	"time"
)

func compactEnabled(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "immersive"))
	return err == nil
}

func saveCompact(dir string, enabled bool) error {
	path := filepath.Join(dir, "immersive")
	if enabled {
		return os.WriteFile(path, nil, 0600)
	}
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// Keep network I/O off the controls loop. Only install the release the
// user was shown, and serialize checks, downloads and retries.
func viewerUpdates(ctx context.Context, o *output, requests <-chan string) {
	up := NewUpdater()
	up.startup(ctx)
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	var pending *UpdateInfo
	for {
		var action string
		select {
		case <-ctx.Done():
			return
		case action = <-requests:
		case <-timer.C:
			timer.Reset(4 * time.Hour)
			if Version == "dev" {
				continue
			}
		}
		if action == "install" {
			if pending == nil {
				continue
			}
			o.status(ctx, "installing", "업데이트 다운로드 및 서명 확인 중…")
			msg, err := up.DownloadAndInstall(pending.DownloadURL)
			if err != nil {
				o.status(ctx, "installFailed", "업데이트 실패 · 다시 시도해 주세요")
				continue
			}
			pending = nil
			o.status(ctx, "upToDate", msg)
			continue
		}
		info, err := up.CheckForUpdate()
		if err != nil {
			if action == "update" {
				o.status(ctx, "notice", "업데이트 확인 실패")
			}
			continue
		}
		if info.Available {
			pending = info
			o.status(ctx, "upgrade", info.LatestVer)
		} else if action == "update" {
			pending = nil
			o.status(ctx, "upToDate", "현재 버전  "+Version)
		}
	}
}
