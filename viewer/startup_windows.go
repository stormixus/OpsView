package main

import (
	"fmt"
	"os/exec"

	"golang.org/x/sys/windows"
)

func init() {
	reportStartupError = func(err error) {
		reason := err.Error()
		if exit, ok := err.(*exec.ExitError); ok {
			reason = fmt.Sprintf("0x%08X", uint32(exit.ExitCode()))
		}
		text, _ := windows.UTF16PtrFromString("OpsView 화면을 실행할 수 없습니다.\n" + reason)
		title, _ := windows.UTF16PtrFromString("OpsView " + Version)
		windows.MessageBox(0, text, title, windows.MB_ICONERROR)
	}
}
