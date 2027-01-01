package main

import (
	"database/sql"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/opt"
)

// Read only the old OpsView app's own storage. Keep the PIN in the host,
// never in the Blood event stream or the new relay-url file.
type savedLogin struct{ Address, PIN string }

func legacyLogin(host, port, pin string) savedLogin {
	if host == "" || strings.ContainsAny(host, "/\\@?#%: \t\n\r") || len(pin) != 6 || strings.Trim(pin, "0123456789") != "" {
		return savedLogin{}
	}
	// Wails forced TLS on 443 for DNS names, regardless of the port field.
	if strings.Contains(host, ".") && net.ParseIP(host) == nil && !strings.HasSuffix(strings.ToLower(host), ".local") {
		port = "443"
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return savedLogin{}
	}
	address := "ws://" + net.JoinHostPort(host, port)
	if port == "443" {
		address = "wss://" + host
	}
	return savedLogin{address, pin}
}

func (s savedLogin) matches(address string) bool {
	if s.PIN == "" {
		return false
	}
	a, err := watchURL(address)
	if err != nil {
		return false
	}
	b, err := watchURL(s.Address)
	if err != nil {
		return false
	}
	for _, u := range []*url.URL{a, b} {
		if u.Scheme == "wss" && u.Port() == "443" {
			u.Host = u.Hostname()
		}
	}
	return a.Scheme == b.Scheme && strings.EqualFold(a.Host, b.Host)
}

func previousLogin() savedLogin {
	switch runtime.GOOS {
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return savedLogin{}
		}
		root := filepath.Join(home, "Library/WebKit/com.wails.opsview-viewer/WebsiteData/Default")
		dirs, _ := os.ReadDir(root)
		for _, d := range dirs {
			if d.IsDir() {
				if s := webkitLogin(filepath.Join(root, d.Name(), d.Name())); s.PIN != "" {
					return s
				}
			}
		}
	case "windows":
		if base := os.Getenv("APPDATA"); base != "" {
			return webviewLogin(filepath.Join(base, "opsview-viewer.exe", "EBWebView", "Default", "Local Storage", "leveldb"))
		}
	}
	return savedLogin{}
}

// WebKit's origin file contains the top-level and frame origins (wails://wails).
const wailsSite = "\x05\x00\x00\x00\x01wails\x05\x00\x00\x00\x01wails\x00"
const wailsOrigin = wailsSite + wailsSite

func webkitLogin(dir string) savedLogin {
	origin, err := os.ReadFile(filepath.Join(dir, "origin"))
	if err != nil || string(origin) != wailsOrigin {
		return savedLogin{}
	}
	path := url.URL{Scheme: "file", Path: filepath.Join(dir, "LocalStorage", "localstorage.sqlite3"), RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", path.String())
	if err != nil {
		return savedLogin{}
	}
	defer db.Close()
	var host, port, pin []byte
	err = db.QueryRow("SELECT h.value,p.value,s.value FROM ItemTable h,ItemTable p,ItemTable s WHERE h.key='opsview_relay_ip' AND p.key='opsview_relay_port' AND s.key='opsview_pin'").Scan(&host, &port, &pin)
	if err != nil {
		return savedLogin{}
	}
	return legacyLogin(storageText(host), storageText(port), storageText(pin))
}

// These three values contain ASCII, encoded as single bytes or UTF-16LE.
func storageText(b []byte) string {
	if len(b) > 1 && b[1] == 0 {
		if len(b)%2 != 0 {
			return ""
		}
		for i := 0; i < len(b); i += 2 {
			if b[i+1] != 0 {
				return ""
			}
			b[i/2] = b[i]
		}
		b = b[:len(b)/2]
	}
	return string(b)
}

func webviewLogin(dir string) savedLogin {
	db, err := leveldb.OpenFile(dir, &opt.Options{ReadOnly: true, ErrorIfMissing: true})
	if err != nil {
		return savedLogin{}
	}
	defer db.Close()
	get := func(key string) string {
		b, err := db.Get([]byte("_http://wails.localhost\x00\x01opsview_"+key), nil)
		if err != nil || len(b) < 2 || b[0] > 1 {
			return ""
		}
		return storageText(b[1:])
	}
	return legacyLogin(get("relay_ip"), get("relay_port"), get("pin"))
}
