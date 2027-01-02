package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"
)

var panelOpen atomic.Bool

type panelStatus struct {
	State   string `json:"state"`
	Load    string `json:"load"`
	Address string `json:"address"`
	Site    string `json:"site"`
	Quality int    `json:"quality"`
	Auto    bool   `json:"auto"`
	PIN     string `json:"pin"`
	Note    string `json:"note"`
}

type processMeter struct {
	when  time.Time
	ticks uint64
}

var memoryInfo = windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

func (m *processMeter) sample() string {
	h := windows.CurrentProcess()
	var info struct {
		Size, Faults  uint32
		Peak, Working uintptr
		More          [6]uintptr
	}
	info.Size = uint32(unsafe.Sizeof(info))
	var start, exit, kernel, user windows.Filetime
	if memoryInfo.Find() != nil || windows.GetProcessTimes(h, &start, &exit, &kernel, &user) != nil {
		return "사용량 확인 불가"
	}
	if ok, _, _ := memoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&info)), uintptr(info.Size)); ok == 0 {
		return "사용량 확인 불가"
	}
	ticks := (uint64(kernel.HighDateTime)<<32 | uint64(kernel.LowDateTime)) + (uint64(user.HighDateTime)<<32 | uint64(user.LowDateTime))
	now := time.Now()
	cpu := "측정 중"
	if !m.when.IsZero() && now.After(m.when) && ticks >= m.ticks {
		cpu = fmt.Sprintf("%.1f%%", float64(ticks-m.ticks)*1e-5/now.Sub(m.when).Seconds()/float64(runtime.NumCPU()))
	}
	m.when = now
	m.ticks = ticks
	return fmt.Sprintf("CPU  %s     메모리  %.1f MiB", cpu, float64(info.Working)/(1<<20))
}
func panelState() string {
	trayAgentMu.Lock()
	a := trayAgent
	trayAgentMu.Unlock()
	if a == nil {
		return "일시정지"
	}
	a.connMu.Lock()
	defer a.connMu.Unlock()
	if a.conn == nil {
		return "연결 대기"
	}
	return "연결됨"
}

// Only the private child pipe carries the PIN. The publisher token stays in the agent.
func openAgentPanel() {
	if !panelOpen.CompareAndSwap(false, true) {
		return
	}
	defer panelOpen.Store(false)
	exe, err := os.Executable()
	if err != nil {
		showSettings()
		return
	}
	cmd := exec.Command(filepath.Join(filepath.Dir(exe), "opsview-panel.exe"))
	input, err := cmd.StdinPipe()
	if err != nil {
		showSettings()
		return
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		showSettings()
		return
	}
	defer output.Close()
	if err = cmd.Start(); err != nil {
		showSettings()
		return
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	cfg := loadConfig()
	pin, _ := loadOrCreateAgentPIN()
	s := panelStatus{Address: cfg.RelayURL, Site: cfg.AgentID, Auto: cfg.AutoStart, Quality: cfg.Profile, PIN: pin}
	actions := make(chan panelAction)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		defer close(actions)
		scanner := bufio.NewScanner(output)
		for scanner.Scan() {
			var a panelAction
			if json.Unmarshal(scanner.Bytes(), &a) != nil {
				return
			}
			select {
			case actions <- a:
			case <-stop:
				return
			}
		}
	}()
	var meter processMeter
	write := json.NewEncoder(input)
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	checked := make(chan string, 1)
	checking := false
	for {
		s.State = panelState()
		s.Load = meter.sample()
		if write.Encode(s) != nil {
			return
		}
		s.PIN = ""
		select {
		case <-tick.C:
		case note := <-checked:
			checking = false
			s.Note = note
		case a, ok := <-actions:
			if !ok {
				return
			}
			switch a.Action {
			case "advanced":
				showSettings()
				return
			case "check":
				if !checking {
					checking = true
					s.Note = "업데이트 확인 중"
					go func() {
						info, err := CheckForUpdate()
						if err != nil {
							checked <- "업데이트 확인 실패"
						} else if info.Available {
							checked <- "새 버전 사용 가능 · " + info.LatestVer
						} else {
							checked <- "최신 버전입니다"
						}
					}()
				}
			case "save":
				current := loadConfig()
				next, err := a.apply(current)
				if err != nil {
					s.Note = "릴레이 주소와 설정을 확인하세요"
					continue
				}
				if next == current {
					s.Note = "변경 사항 없음"
					continue
				}
				if saveConfig(next) != nil {
					s.Note = "저장 실패"
					continue
				}
				if current.AutoStart != next.AutoStart {
					setAutoStart(next.AutoStart)
					syncTrayAutoStart(next.AutoStart)
				}
				s.Note = "저장 완료"
				if current.RelayURL != next.RelayURL || current.AgentID != next.AgentID || current.Profile != next.Profile {
					restartAgentIfRunning()
				}
			}
		}
	}
}
