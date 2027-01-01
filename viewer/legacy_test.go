package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/syndtr/goleveldb/leveldb"
)

func TestSavedRelayScope(t *testing.T) {
	s := legacyLogin("cam.example.com", "8080", "003912")
	for _, addr := range []string{"wss://CAM.example.com:443/watch", "https://cam.example.com", "cam.example.com"} {
		if !s.matches(addr) {
			t.Errorf("expected saved login for %s", addr)
		}
	}
	for _, addr := range []string{"ws://cam.example.com", "wss://cam.example.com:444", "cam.example.com.evil", "wss://cam.example.com@evil.example", "wss://cam.example.com/path", ""} {
		if s.matches(addr) {
			t.Errorf("unexpected saved login for %s", addr)
		}
	}
	if legacyLogin("cam.example.com", "443", "12x456").PIN != "" {
		t.Fatal("invalid PIN accepted")
	}
	if !legacyLogin("192.168.0.2", "8000", "000012").matches("ws://192.168.0.2:8000") {
		t.Fatal("LAN relay")
	}
}
func TestLegacyWebKit(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS WebKit data layout")
	}
	dir := filepath.Join(t.TempDir(), "site", "site")
	if err := os.MkdirAll(filepath.Join(dir, "LocalStorage"), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "LocalStorage", "localstorage.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("CREATE TABLE ItemTable(key TEXT PRIMARY KEY,value BLOB);INSERT INTO ItemTable VALUES ('opsview_pin',x'300031003200330034003500'),('opsview_relay_ip','cam.example.com'),('opsview_relay_port','443')"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if webkitLogin(dir).PIN != "" {
		t.Fatal("unknown origin")
	}
	if err := os.WriteFile(filepath.Join(dir, "origin"), []byte(wailsOrigin), 0600); err != nil {
		t.Fatal(err)
	}
	if s := webkitLogin(dir); s.PIN != "012345" || !s.matches("cam.example.com") {
		t.Fatal("missing WebKit login")
	}
}
func TestLegacyWebView2(t *testing.T) {
	dir := t.TempDir()
	db, err := leveldb.OpenFile(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{"relay_ip": "cam.example.com", "relay_port": "443", "pin": "001234"} {
		if err := db.Put([]byte("_http://wails.localhost\x00\x01opsview_"+key), []byte("\x01"+value), nil); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	if s := webviewLogin(dir); s.PIN != "001234" || !s.matches("cam.example.com") {
		t.Fatal("missing WebView2 login")
	}
}
