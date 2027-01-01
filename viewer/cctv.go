package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/xml"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/jpeg"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/draw"
	_ "modernc.org/sqlite"
)

// --- Data types exposed to frontend ---

type DVRConfig struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Addr          string `json:"addr"`
	Port          int    `json:"port"`
	ExtAddr       string `json:"ext_addr,omitempty"`
	ExtPort       int    `json:"ext_port,omitempty"`
	Username      string `json:"username"`
	Password      string `json:"password"`
	RefreshRate   int    `json:"refresh_rate"`   // snapshot interval in ms (default 2000)
	StreamQuality string `json:"stream_quality"` // "main" or "sub"
	Protocol      string `json:"protocol"`       // "isapi" or "rtsp"
	CreatedAt     string `json:"created_at"`
}

type ChannelConfig struct {
	ID      int    `json:"id"`
	DVRID   int64  `json:"dvr_id"`
	ChNum   int    `json:"ch_num"`
	Name    string `json:"name"`
	Order   int    `json:"order"`
	Enabled bool   `json:"enabled"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
}

// CCTVManager handles multiple DVR connections and channel configuration via SQLite.
type CCTVManager struct {
	ctx         context.Context
	mu          sync.RWMutex
	db          *sql.DB
	dbPath      string
	client      *http.Client
	shortClient *http.Client // short timeout for fallback ISAPI probes
	esrganPath  string
	esrganSem   chan struct{}             // limits concurrent ESRGAN to 1
	streams     map[string]*channelStream // key: "{dvrID}_{chNum}"
	streamsMu   sync.Mutex
}

func NewCCTVManager() *CCTVManager {
	home, _ := os.UserHomeDir()
	dbDir := filepath.Join(home, ".opsview")
	os.MkdirAll(dbDir, 0755)

	dbPath := filepath.Join(dbDir, "cctv.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		log.Fatalf("[cctv] open db: %v", err)
	}

	m := &CCTVManager{
		db:          db,
		dbPath:      dbPath,
		client:      &http.Client{Timeout: 10 * time.Second},
		shortClient: &http.Client{Timeout: 3 * time.Second},
		esrganSem:   make(chan struct{}, 1),
		streams:     make(map[string]*channelStream),
	}
	m.migrate()
	m.initESRGAN()
	return m
}

func (m *CCTVManager) startup(ctx context.Context) {
	m.ctx = ctx
}

func (m *CCTVManager) migrate() {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS dvrs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL DEFAULT '',
			addr TEXT NOT NULL,
			port INTEGER NOT NULL DEFAULT 80,
			username TEXT NOT NULL DEFAULT 'admin',
			password TEXT NOT NULL DEFAULT '',
			refresh_rate INTEGER NOT NULL DEFAULT 2000,
			stream_quality TEXT NOT NULL DEFAULT 'sub',
			protocol TEXT NOT NULL DEFAULT 'isapi',
			created_at TEXT NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS camera_profiles (
			dvr_id INTEGER NOT NULL REFERENCES dvrs(id) ON DELETE CASCADE,
			token TEXT NOT NULL, ch_num INTEGER NOT NULL, present INTEGER NOT NULL DEFAULT 1,
			PRIMARY KEY(dvr_id, token), UNIQUE(dvr_id, ch_num)
		)`,
		`CREATE TABLE IF NOT EXISTS channels (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			dvr_id INTEGER NOT NULL REFERENCES dvrs(id) ON DELETE CASCADE,
			ch_num INTEGER NOT NULL,
			name TEXT NOT NULL DEFAULT '',
			display_order INTEGER NOT NULL DEFAULT 0,
			enabled INTEGER NOT NULL DEFAULT 1,
			width INTEGER NOT NULL DEFAULT 0,
			height INTEGER NOT NULL DEFAULT 0,
			UNIQUE(dvr_id, ch_num)
		)`,
	}
	for _, s := range stmts {
		if _, err := m.db.Exec(s); err != nil {
			log.Printf("[cctv] migrate: %v", err)
		}
	}
	// Add protocol column for existing databases
	m.db.Exec(`ALTER TABLE dvrs ADD COLUMN protocol TEXT NOT NULL DEFAULT 'isapi'`)
	// Add display_order column for DVR tab ordering
	m.db.Exec(`ALTER TABLE dvrs ADD COLUMN display_order INTEGER NOT NULL DEFAULT 0`)
	for _, stmt := range []string{
		`ALTER TABLE dvrs ADD COLUMN ext_addr TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE dvrs ADD COLUMN ext_port INTEGER NOT NULL DEFAULT 0`,
	} {
		if _, err := m.db.Exec(stmt); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			log.Printf("[cctv] migrate alter: %v", err)
		}
	}
}

// --- DVR CRUD ---

func (m *CCTVManager) ListDVRs() ([]DVRConfig, error) {
	rows, err := m.db.Query(`SELECT id, name, addr, port, ext_addr, ext_port, username, password, refresh_rate, stream_quality, protocol, created_at FROM dvrs ORDER BY display_order, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var dvrs []DVRConfig
	for rows.Next() {
		var d DVRConfig
		if err := rows.Scan(&d.ID, &d.Name, &d.Addr, &d.Port, &d.ExtAddr, &d.ExtPort, &d.Username, &d.Password, &d.RefreshRate, &d.StreamQuality, &d.Protocol, &d.CreatedAt); err != nil {
			return nil, err
		}
		dvrs = append(dvrs, d)
	}
	return dvrs, rows.Err()
}

func (m *CCTVManager) AddDVR(name, addr string, port int, extAddr string, extPort int, username, password, protocol string) (DVRConfig, error) {
	if name == "" {
		name = addr
	}
	if protocol == "" {
		protocol = "isapi"
	}
	res, err := m.db.Exec(`INSERT INTO dvrs (name, addr, port, ext_addr, ext_port, username, password, protocol) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		name, addr, port, extAddr, extPort, username, password, protocol)
	if err != nil {
		return DVRConfig{}, err
	}
	id, _ := res.LastInsertId()
	return DVRConfig{ID: id, Name: name, Addr: addr, Port: port, ExtAddr: extAddr, ExtPort: extPort, Username: username, Password: password, RefreshRate: 2000, StreamQuality: "sub", Protocol: protocol}, nil
}

func (m *CCTVManager) UpdateDVR(id int64, name, addr string, port int, extAddr string, extPort int, username, password string, refreshRate int, streamQuality, protocol string) error {
	if protocol == "" {
		protocol = "auto"
	}
	_, err := m.db.Exec(`UPDATE dvrs SET name=?, addr=?, port=?, ext_addr=?, ext_port=?, username=?, password=?, refresh_rate=?, stream_quality=?, protocol=? WHERE id=?`,
		name, addr, port, extAddr, extPort, username, password, refreshRate, streamQuality, protocol, id)
	return err
}

func (m *CCTVManager) DeleteDVR(id int64) error {
	_, err := m.db.Exec(`DELETE FROM dvrs WHERE id=?`, id)
	return err
}

// --- Channel management ---

func (m *CCTVManager) ListChannels(dvrID int64) ([]ChannelConfig, error) {
	rows, err := m.db.Query(`SELECT id, dvr_id, ch_num, name, display_order, enabled, width, height FROM channels AS c WHERE dvr_id=?
        AND (NOT EXISTS (SELECT 1 FROM dvrs WHERE id=c.dvr_id AND protocol='onvif')
          OR EXISTS (SELECT 1 FROM camera_profiles p WHERE p.dvr_id=c.dvr_id AND p.ch_num=c.ch_num AND p.present=1))
        ORDER BY display_order`, dvrID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var chs []ChannelConfig
	for rows.Next() {
		var ch ChannelConfig
		var en int
		if err := rows.Scan(&ch.ID, &ch.DVRID, &ch.ChNum, &ch.Name, &ch.Order, &en, &ch.Width, &ch.Height); err != nil {
			return nil, err
		}
		ch.Enabled = en == 1
		chs = append(chs, ch)
	}
	return chs, rows.Err()
}

func (m *CCTVManager) DiscoverChannels(dvrID int64) ([]ChannelConfig, error) {
	dvr, err := m.getDVR(dvrID)
	if err != nil {
		return nil, err
	}

	if dvr.Protocol == "auto" || dvr.Protocol == "" {
		dvr.Protocol = m.streamProtocolFor(dvr)
		// Save the discovered protocol for future rapid access
		m.db.Exec(`UPDATE dvrs SET protocol=? WHERE id=?`, dvr.Protocol, dvr.ID)
	}

	discovered, err := m.discoverWithProtocol(dvr)
	if (err != nil || len(discovered) == 0) && dvr.Protocol != "auto" && dvr.Protocol != "onvif" {
		log.Printf("[cctv] %s discovery failed for DVR %d, re-probing protocol", dvr.Protocol, dvr.ID)
		origProto := dvr.Protocol
		dvr.Protocol = m.probeDVRProtocol(dvr)
		if dvr.Protocol != origProto {
			m.db.Exec(`UPDATE dvrs SET protocol=? WHERE id=?`, dvr.Protocol, dvr.ID)
			discovered, err = m.discoverWithProtocol(dvr)
		}
	}
	if err != nil {
		return nil, err
	}
	discovered = normalizeDetectedChannels(discovered)

	// Upsert channels
	for _, ch := range discovered {
		_, err := m.db.Exec(`INSERT INTO channels (dvr_id, ch_num, name, display_order, enabled, width, height)
			VALUES (?, ?, ?, ?, 1, ?, ?)
			ON CONFLICT(dvr_id, ch_num) DO UPDATE SET width=excluded.width, height=excluded.height`,
			dvrID, ch.ChNum, ch.Name, ch.Order, ch.Width, ch.Height)
		if err != nil {
			log.Printf("[cctv] upsert ch %d: %v", ch.ChNum, err)
		}
	}

	return m.ListChannels(dvrID)
}

func (m *CCTVManager) RediscoverAllChannels() ([]ChannelConfig, error) {
	dvrs, err := m.ListDVRs()
	if err != nil {
		return nil, err
	}
	if _, err := m.db.Exec(`DELETE FROM channels WHERE dvr_id NOT IN (SELECT id FROM dvrs WHERE protocol='onvif')`); err != nil {
		return nil, fmt.Errorf("clear channels: %w", err)
	}
	var all []ChannelConfig
	for _, dvr := range dvrs {
		chs, err := m.DiscoverChannels(dvr.ID)
		if err != nil {
			log.Printf("[cctv] rediscover DVR %d (%s): %v", dvr.ID, dvr.Name, err)
			continue
		}
		all = append(all, chs...)
	}
	return all, nil
}

func (m *CCTVManager) discoverWithProtocol(dvr DVRConfig) ([]ChannelConfig, error) {
	switch dvr.Protocol {
	case "onvif":
		return m.discoverONVIFProfiles(dvr)
	case "rtsp":
		return m.discoverFromDVRRTSP(dvr)
	case "dahua":
		return m.discoverFromDVRDahua(dvr)
	default:
		return m.discoverFromDVRISAPI(dvr)
	}
}

func (m *CCTVManager) UpdateChannel(id int, name string, order int, enabled bool) error {
	en := 0
	if enabled {
		en = 1
	}
	_, err := m.db.Exec(`UPDATE channels SET name=?, display_order=?, enabled=? WHERE id=?`, name, order, en, id)
	return err
}

func (m *CCTVManager) ReorderDVRs(orderedIDs []int64) error {
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() // no-op after a successful Commit
	for i, id := range orderedIDs {
		if _, err := tx.Exec(`UPDATE dvrs SET display_order=? WHERE id=?`, i, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (m *CCTVManager) ReorderChannels(dvrID int64, orderedChNums []int) error {
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() // no-op after a successful Commit
	for i, chNum := range orderedChNums {
		if _, err := tx.Exec(`UPDATE channels SET display_order=? WHERE dvr_id=? AND ch_num=?`, i, dvrID, chNum); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// --- Snapshot fetching with auto resolution detection ---

func (m *CCTVManager) FetchSnapshot(dvrID int64, chNum int, upscale int, aiUpscale bool) ([]byte, error) {
	dvr, err := m.getDVR(dvrID)
	if err != nil {
		return nil, err
	}

	var data []byte
	switch dvr.Protocol {
	case "rtsp":
		// Try ISAPI first (faster, no ffmpeg needed) — Hikvision DVRs support both
		data, err = m.fetchSnapshotISAPIOnPort(dvr, chNum, 80)
		if err != nil {
			data, err = m.fetchSnapshotRTSP(dvr, chNum)
		}
	case "dahua":
		data, err = m.fetchSnapshotDahua(dvr, chNum)
	default: // "isapi"
		data, err = m.fetchSnapshotISAPI(dvr, chNum)
	}
	if err != nil {
		return nil, err
	}

	// Auto-detect resolution from JPEG and update DB (only if not yet known)
	m.maybeDetectResolution(dvrID, chNum, data)

	// Upscale if requested
	if upscale > 1 {
		if aiUpscale && m.hasESRGAN() {
			// Try to acquire semaphore (non-blocking); fall back to bicubic if busy
			select {
			case m.esrganSem <- struct{}{}:
				scaled, esrErr := m.upscaleESRGAN(data, upscale)
				<-m.esrganSem
				if esrErr == nil {
					return scaled, nil
				}
				log.Printf("[cctv] esrgan ch%d: %v, falling back to bicubic", chNum, esrErr)
			default:
				log.Printf("[cctv] esrgan busy, ch%d using bicubic", chNum)
			}
		}
		data, err = m.upscaleBicubic(data, upscale)
		if err != nil {
			log.Printf("[cctv] upscale ch%d: %v", chNum, err)
		}
	}

	return data, nil
}

// fetchSnapshotISAPI fetches a snapshot via Hikvision ISAPI HTTP REST.
func (m *CCTVManager) fetchSnapshotISAPI(dvr DVRConfig, chNum int) ([]byte, error) {
	streamID := "02"
	if dvr.StreamQuality == "main" {
		streamID = "01"
	}

	url := fmt.Sprintf("http://%s:%d/ISAPI/Streaming/channels/%d%s/picture",
		dvr.Addr, dvr.Port, chNum, streamID)

	req, _ := http.NewRequest("GET", url, nil)
	req.SetBasicAuth(dvr.Username, dvr.Password)

	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("DVR returned %d", resp.StatusCode)
	}

	return io.ReadAll(resp.Body)
}

// fetchSnapshotISAPIOnPort tries ISAPI snapshot on a specific port (for RTSP DVRs that also have ISAPI).
func (m *CCTVManager) fetchSnapshotISAPIOnPort(dvr DVRConfig, chNum int, port int) ([]byte, error) {
	streamID := "02"
	if dvr.StreamQuality == "main" {
		streamID = "01"
	}
	url := fmt.Sprintf("http://%s:%d/ISAPI/Streaming/channels/%d%s/picture",
		dvr.Addr, port, chNum, streamID)
	req, _ := http.NewRequest("GET", url, nil)
	req.SetBasicAuth(dvr.Username, dvr.Password)

	resp, err := m.shortClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("ISAPI port %d returned %d", port, resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

// upscaleBicubic scales up using CatmullRom bicubic interpolation (fast fallback).
func (m *CCTVManager) upscaleBicubic(data []byte, factor int) ([]byte, error) {
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return data, err
	}

	bounds := src.Bounds()
	newW := bounds.Dx() * factor
	newH := bounds.Dy() * factor

	dst := image.NewRGBA(image.Rect(0, 0, newW, newH))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, bounds, draw.Over, nil)

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 90}); err != nil {
		return data, err
	}
	return buf.Bytes(), nil
}

// hasESRGAN checks if realesrgan-ncnn-vulkan is available.
func (m *CCTVManager) hasESRGAN() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.esrganPath != ""
}

// initESRGAN detects the realesrgan-ncnn-vulkan binary at startup.
func (m *CCTVManager) initESRGAN() {
	// Check common locations
	candidates := []string{
		"realesrgan-ncnn-vulkan",
	}
	// Check bundled path next to the executable
	if execPath, err := os.Executable(); err == nil {
		dir := filepath.Dir(execPath)
		candidates = append(candidates,
			filepath.Join(dir, "realesrgan-ncnn-vulkan"),
			filepath.Join(dir, "esrgan", "realesrgan-ncnn-vulkan"),
			// macOS .app bundle: Contents/MacOS/../Resources/esrgan/
			filepath.Join(dir, "..", "Resources", "esrgan", "realesrgan-ncnn-vulkan"),
		)
	}
	// Check user data dir
	home, _ := os.UserHomeDir()
	candidates = append(candidates,
		filepath.Join(home, ".opsview", "realesrgan-ncnn-vulkan"),
	)

	for _, c := range candidates {
		if p, err := exec.LookPath(c); err == nil {
			m.mu.Lock()
			m.esrganPath = p
			m.mu.Unlock()
			log.Printf("[cctv] Real-ESRGAN found: %s", p)
			return
		}
	}
	log.Printf("[cctv] Real-ESRGAN not found, using bicubic upscaling")
}

// upscaleESRGAN uses realesrgan-ncnn-vulkan for AI super-resolution.
func (m *CCTVManager) upscaleESRGAN(data []byte, scale int) ([]byte, error) {
	m.mu.RLock()
	esrganPath := m.esrganPath
	m.mu.RUnlock()

	if esrganPath == "" {
		return nil, fmt.Errorf("esrgan not available")
	}

	// Clamp scale to supported values (2, 3, 4)
	if scale < 2 {
		scale = 2
	}
	if scale > 4 {
		scale = 4
	}

	// Write input to temp file
	tmpIn := filepath.Join(os.TempDir(), fmt.Sprintf("opsview-esrgan-in-%d.jpg", time.Now().UnixNano()))
	tmpOut := filepath.Join(os.TempDir(), fmt.Sprintf("opsview-esrgan-out-%d.jpg", time.Now().UnixNano()))
	defer os.Remove(tmpIn)
	defer os.Remove(tmpOut)

	if err := os.WriteFile(tmpIn, data, 0644); err != nil {
		return nil, err
	}

	// Models directory is next to the binary
	modelsDir := filepath.Join(filepath.Dir(esrganPath), "models")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, esrganPath,
		"-i", tmpIn,
		"-o", tmpOut,
		"-s", fmt.Sprintf("%d", scale),
		"-n", "realesrgan-x4plus",
		"-m", modelsDir,
		"-f", "jpg",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("esrgan timeout (10s)")
		}
		return nil, fmt.Errorf("%w: %s", err, string(out))
	}

	result, err := os.ReadFile(tmpOut)
	if err != nil {
		return nil, err
	}
	return result, nil
}

// maybeDetectResolution checks resolution only when DB has no value yet, avoiding goroutine spam.
func (m *CCTVManager) maybeDetectResolution(dvrID int64, chNum int, jpegData []byte) {
	var w, h int
	m.db.QueryRow(`SELECT width, height FROM channels WHERE dvr_id=? AND ch_num=?`, dvrID, chNum).Scan(&w, &h)
	if w > 0 && h > 0 {
		return // already known
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(jpegData))
	if err != nil {
		return
	}
	if cfg.Width > 0 && cfg.Height > 0 {
		m.db.Exec(`UPDATE channels SET width=?, height=? WHERE dvr_id=? AND ch_num=?`,
			cfg.Width, cfg.Height, dvrID, chNum)
	}
}

// --- Auto Detection (Probing) ---

func (m *CCTVManager) probeDVRProtocol(dvr DVRConfig) string {
	// 1. Try Hikvision ISAPI
	urlHik := fmt.Sprintf("http://%s:%d/ISAPI/System/deviceInfo", dvr.Addr, dvr.Port)
	reqHik, _ := http.NewRequest("GET", urlHik, nil)
	reqHik.SetBasicAuth(dvr.Username, dvr.Password)
	if respHik, err := m.shortClient.Do(reqHik); err == nil {
		respHik.Body.Close()
		if respHik.StatusCode == 200 {
			log.Printf("[cctv] Probed ISAPI (Hikvision) for %s:%d", dvr.Addr, dvr.Port)
			return "isapi"
		}
	}

	// 2. Try Dahua CGI
	urlDahua := fmt.Sprintf("http://%s:%d/cgi-bin/magicBox.cgi?action=getSystemInfo", dvr.Addr, dvr.Port)
	reqDahua, _ := http.NewRequest("GET", urlDahua, nil)
	// Dahua requires Digest Auth usually, but basic might work or at least return 401 unauth
	reqDahua.SetBasicAuth(dvr.Username, dvr.Password)
	if respDahua, err := m.shortClient.Do(reqDahua); err == nil {
		respDahua.Body.Close()
		// Even if 401 Unauthorized, if it responds to CGI it's likely Dahua
		if respDahua.StatusCode == 200 || respDahua.StatusCode == 401 {
			log.Printf("[cctv] Probed Dahua CGI for %s:%d", dvr.Addr, dvr.Port)
			return "dahua"
		}
	}

	// 3. Fallback to generic RTSP profile if port is alive but HTTP APIs fail
	log.Printf("[cctv] Probe fallback to RTSP for %s:%d", dvr.Addr, dvr.Port)
	return "rtsp"
}

// streamProtocolFor decides the streaming protocol for a DVR. It detects the
// vendor via probeDVRProtocol, then prefers live "rtsp" whenever the RTSP port
// is reachable — a Hikvision/Dahua DVR exposes both ISAPI/CGI (HTTP snapshot)
// and RTSP (live H264/H265), and using the snapshot API for live view silently
// downgrades it to slow 2s snapshot polling. ISAPI/CGI stays the snapshot
// fallback for the rtsp path. Only a device with no reachable RTSP port stays
// in snapshot ("isapi"/"dahua") mode. Unlike probeDVRProtocol (used by the LAN
// scanner for vendor detection), this is the right call for actually viewing.
func (m *CCTVManager) streamProtocolFor(dvr DVRConfig) string {
	vendor := m.probeDVRProtocol(dvr)
	if vendor == "rtsp" {
		return vendor // already RTSP, nothing to prefer
	}
	if checkRTSPPort(dvr.Addr, rtspPortFor(dvr)) {
		log.Printf("[cctv] %s at %s also serves RTSP %d — using live RTSP over snapshot", vendor, dvr.Addr, rtspPortFor(dvr))
		return "rtsp"
	}
	log.Printf("[cctv] %s at %s has no reachable RTSP — snapshot mode", vendor, dvr.Addr)
	return vendor
}

// ProbeReachable reports whether the DVR HTTP/RTSP ports are reachable from this machine (LAN).
func (m *CCTVManager) ProbeReachable(addr string, port int, username, password string) bool {
	addr = strings.TrimSpace(addr)
	if addr == "" || port <= 0 {
		return false
	}
	dvr := DVRConfig{Addr: addr, Port: port, Username: username, Password: password}
	switch m.probeDVRProtocol(dvr) {
	case "isapi", "dahua":
		return true
	default:
		if probeTCPPort(addr, port) {
			return true
		}
		if port != 554 {
			return probeTCPPort(addr, 554)
		}
		return false
	}
}

func probeTCPPort(addr string, port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(addr, strconv.Itoa(port)), 1500*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// --- Dahua CGI Support ---

func (m *CCTVManager) fetchSnapshotDahua(dvr DVRConfig, chNum int) ([]byte, error) {
	// Dahua channels are usually 1-indexed in CGI
	streamID := 1 // 1 for Main, 2 for Extra1 (Substream)
	if dvr.StreamQuality == "sub" {
		streamID = 2
	}
	url := fmt.Sprintf("http://%s:%d/cgi-bin/snapshot.cgi?channel=%d&subtype=%d", dvr.Addr, dvr.Port, chNum, streamID)

	// Note: We're using standard Digest Transport implementation or basic auth.
	// Many Dahua DVRs require digest auth.
	// For simplicity in this example, assuming Basic works or is configured to work.
	req, _ := http.NewRequest("GET", url, nil)
	req.SetBasicAuth(dvr.Username, dvr.Password)

	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("Dahua snapshot returned %d", resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

func (m *CCTVManager) discoverFromDVRDahua(dvr DVRConfig) ([]ChannelConfig, error) {
	// Try to get video input channels
	url := fmt.Sprintf("http://%s:%d/cgi-bin/devVideoInput.cgi?action=getCaps", dvr.Addr, dvr.Port)
	req, _ := http.NewRequest("GET", url, nil)
	req.SetBasicAuth(dvr.Username, dvr.Password)

	resp, err := m.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Dahua connect error: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("Dahua returned %d", resp.StatusCode)
	}

	_, err = io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("Read Dahua response error: %w", err)
	}

	// Rough response parse to count 'caps[0]' etc or just default to 4-16 if hard to parse.
	// For robust dahua, parsing the magicBox `VideoInBaseCaps` gives max channels.
	// Since Dahua plain text Key-Value responses can be messy, we'll try a generic approach if probing MagicBox:

	urlSys := fmt.Sprintf("http://%s:%d/cgi-bin/magicBox.cgi?action=getSystemInfo", dvr.Addr, dvr.Port)
	reqSys, _ := http.NewRequest("GET", urlSys, nil)
	reqSys.SetBasicAuth(dvr.Username, dvr.Password)
	respSys, err := m.client.Do(reqSys)

	var totalChannels = 4 // Safe fallback
	if err == nil {
		defer respSys.Body.Close()
		sysBody, _ := io.ReadAll(respSys.Body)
		// Usually contains "videoInBaseCaps[0].maxTotal=16" or similar
		if bytes.Contains(sysBody, []byte("maxTotal=16")) {
			totalChannels = 16
		}
		if bytes.Contains(sysBody, []byte("maxTotal=32")) {
			totalChannels = 32
		}
		if bytes.Contains(sysBody, []byte("maxTotal=8")) {
			totalChannels = 8
		}
	}

	log.Printf("[cctv] Dahua total discovered channels approx: %d", totalChannels)

	var channels []ChannelConfig
	for ch := 1; ch <= totalChannels; ch++ {
		// Dahua channels often 1-indexed for CGI
		channels = append(channels, ChannelConfig{
			DVRID:  dvr.ID,
			ChNum:  ch,
			Name:   fmt.Sprintf("Channel %d", ch),
			Order:  ch - 1,
			Width:  0, // Will be lazy loaded on first snapshot
			Height: 0,
		})
	}

	return channels, nil
}

// --- Hikvision ISAPI discovery ---

type isAPIChannelList struct {
	XMLName  xml.Name       `xml:"StreamingChannelList"`
	Channels []isAPIChannel `xml:"StreamingChannel"`
}

type isAPIChannel struct {
	ID      int    `xml:"id"`
	Name    string `xml:"channelName"`
	Enabled bool   `xml:"enabled"`
}

type isAPIVideoInfo struct {
	Width  int `xml:"Video>videoResolutionWidth"`
	Height int `xml:"Video>videoResolutionHeight"`
}

type isAPIVideoInputList struct {
	XMLName  xml.Name          `xml:"VideoInputChannelList"`
	Channels []isAPIVideoInput `xml:"VideoInputChannel"`
}

type isAPIVideoInput struct {
	ID   int    `xml:"id"`
	Name string `xml:"inputPort>name"`
}

type isAPIDeviceInfo struct {
	XMLName           xml.Name `xml:"DeviceInfo"`
	DeviceName        string   `xml:"deviceName"`
	AnalogChannelNum  int      `xml:"analogChannelNum"`
	DigitalChannelNum int      `xml:"digitalChannelNum"`
}

func (m *CCTVManager) discoverFromDVRISAPI(dvr DVRConfig) ([]ChannelConfig, error) {
	// Query all available discovery endpoints to ensure we don't miss both physical (analog) and digital (IP/streaming) channels
	videoInputs, err := m.discoverISAPIVideoInputs(dvr)
	if err != nil {
		log.Printf("[cctv] ISAPI video inputs discovery failed: %v", err)
	}

	streamingChannels, streamingErr := m.discoverISAPIStreaming(dvr)
	if streamingErr != nil {
		log.Printf("[cctv] ISAPI streaming discovery failed: %v", streamingErr)
	}

	deviceInfoChannels, devInfoErr := m.discoverISAPIDeviceInfo(dvr)
	if devInfoErr != nil {
		log.Printf("[cctv] ISAPI deviceInfo discovery failed: %v", devInfoErr)
	}

	// Merge all discovered lists to form a comprehensive set of potential channels,
	// then active snapshot checks inside those methods will filter out the unconnected/offline ones.
	merged := mergeDetectedChannels(videoInputs, streamingChannels, deviceInfoChannels)
	if len(merged) == 0 {
		return nil, fmt.Errorf("no channels found via ISAPI")
	}

	log.Printf("[cctv] merged discovery found %d active channels total", len(merged))
	return normalizeDetectedChannels(merged), nil
}

// discoverISAPIDeviceInfo gets total channel count from /ISAPI/System/deviceInfo
// and generates channel list 1..N. This is the most reliable method.
func (m *CCTVManager) discoverISAPIDeviceInfo(dvr DVRConfig) ([]ChannelConfig, error) {
	url := fmt.Sprintf("http://%s:%d/ISAPI/System/deviceInfo", dvr.Addr, dvr.Port)
	req, _ := http.NewRequest("GET", url, nil)
	req.SetBasicAuth(dvr.Username, dvr.Password)

	resp, err := m.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("connect to DVR: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("DVR returned %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	log.Printf("[cctv] ISAPI deviceInfo response: %s", string(body))

	var info isAPIDeviceInfo
	if err := xml.Unmarshal(body, &info); err != nil {
		return nil, fmt.Errorf("parse deviceInfo: %w", err)
	}

	totalChannels := info.AnalogChannelNum + info.DigitalChannelNum
	if totalChannels == 0 {
		return nil, fmt.Errorf("deviceInfo reports 0 channels")
	}
	log.Printf("[cctv] deviceInfo: analog=%d digital=%d total=%d", info.AnalogChannelNum, info.DigitalChannelNum, totalChannels)

	var channels []ChannelConfig
	for ch := 1; ch <= totalChannels; ch++ {
		w, h := m.fetchChannelResolution(dvr, ch)
		if w == 0 || h == 0 {
			continue // Skip unconnected or empty channels
		}
		channels = append(channels, ChannelConfig{
			DVRID:  dvr.ID,
			ChNum:  ch,
			Name:   fmt.Sprintf("Channel %d", ch),
			Order:  ch - 1,
			Width:  w,
			Height: h,
		})
	}
	return channels, nil
}

func (m *CCTVManager) discoverISAPIStreaming(dvr DVRConfig) ([]ChannelConfig, error) {
	url := fmt.Sprintf("http://%s:%d/ISAPI/Streaming/channels", dvr.Addr, dvr.Port)
	req, _ := http.NewRequest("GET", url, nil)
	req.SetBasicAuth(dvr.Username, dvr.Password)

	resp, err := m.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("connect to DVR: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("DVR returned %d: %s", resp.StatusCode, string(body))
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	log.Printf("[cctv] ISAPI streaming channels response (%d bytes): %s", len(body), string(body))

	var list isAPIChannelList
	if err := xml.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("parse channel list: %w", err)
	}

	seen := make(map[int]bool)
	var channels []ChannelConfig
	for _, ch := range list.Channels {
		var chNum int
		if ch.ID >= 100 {
			chNum = ch.ID / 100
		} else {
			chNum = ch.ID
		}
		if chNum == 0 || seen[chNum] {
			continue
		}
		seen[chNum] = true

		name := ch.Name
		if name == "" {
			name = fmt.Sprintf("Channel %d", chNum)
		}

		w, h := m.fetchChannelResolution(dvr, chNum)
		if w == 0 || h == 0 {
			continue // Skip unconnected or empty channels
		}

		channels = append(channels, ChannelConfig{
			DVRID:  dvr.ID,
			ChNum:  chNum,
			Name:   name,
			Order:  chNum - 1,
			Width:  w,
			Height: h,
		})
	}

	return channels, nil
}

func (m *CCTVManager) discoverISAPIVideoInputs(dvr DVRConfig) ([]ChannelConfig, error) {
	url := fmt.Sprintf("http://%s:%d/ISAPI/System/Video/inputs/channels", dvr.Addr, dvr.Port)
	req, _ := http.NewRequest("GET", url, nil)
	req.SetBasicAuth(dvr.Username, dvr.Password)

	resp, err := m.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("connect to DVR: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("DVR returned %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	log.Printf("[cctv] ISAPI video inputs response (%d bytes): %s", len(body), string(body))

	var list isAPIVideoInputList
	if err := xml.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("parse video input list: %w", err)
	}

	var channels []ChannelConfig
	for _, ch := range list.Channels {
		if ch.ID == 0 {
			continue
		}
		name := ch.Name
		if name == "" {
			name = fmt.Sprintf("Channel %d", ch.ID)
		}

		w, h := m.fetchChannelResolution(dvr, ch.ID)
		if w == 0 || h == 0 {
			continue // Skip unconnected or empty channels
		}

		channels = append(channels, ChannelConfig{
			DVRID:  dvr.ID,
			ChNum:  ch.ID,
			Name:   name,
			Order:  ch.ID - 1,
			Width:  w,
			Height: h,
		})
	}

	return channels, nil
}

func (m *CCTVManager) fetchChannelResolution(dvr DVRConfig, chNum int) (int, int) {
	url := fmt.Sprintf("http://%s:%d/ISAPI/Streaming/channels/%d01", dvr.Addr, dvr.Port, chNum)
	req, _ := http.NewRequest("GET", url, nil)
	req.SetBasicAuth(dvr.Username, dvr.Password)

	resp, err := m.client.Do(req)
	if err != nil {
		return 0, 0
	}
	defer resp.Body.Close()

	var info isAPIVideoInfo
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		info.Width = 1920
		info.Height = 1080
	} else if resp.StatusCode == 200 {
		xml.NewDecoder(resp.Body).Decode(&info)
	} else {
		return 0, 0
	}
	return info.Width, info.Height
}

func mergeDetectedChannels(channelSets ...[]ChannelConfig) []ChannelConfig {
	merged := make(map[int]ChannelConfig)
	order := make([]int, 0)

	for _, channels := range channelSets {
		for _, ch := range channels {
			if ch.ChNum == 0 {
				continue
			}
			existing, ok := merged[ch.ChNum]
			if !ok {
				merged[ch.ChNum] = ch
				order = append(order, ch.ChNum)
				continue
			}

			if shouldReplaceDetectedChannelName(existing.Name, ch.Name, ch.ChNum) {
				existing.Name = ch.Name
			}
			if existing.Width == 0 && ch.Width > 0 {
				existing.Width = ch.Width
			}
			if existing.Height == 0 && ch.Height > 0 {
				existing.Height = ch.Height
			}
			merged[ch.ChNum] = existing
		}
	}

	result := make([]ChannelConfig, 0, len(order))
	for _, chNum := range order {
		result = append(result, merged[chNum])
	}
	return result
}

func shouldReplaceDetectedChannelName(current, candidate string, chNum int) bool {
	if candidate == "" {
		return false
	}
	if current == "" {
		return true
	}
	return current == fmt.Sprintf("Channel %d", chNum) && candidate != current
}

func normalizeDetectedChannels(channels []ChannelConfig) []ChannelConfig {
	sort.SliceStable(channels, func(i, j int) bool {
		return channels[i].ChNum < channels[j].ChNum
	})
	for i := range channels {
		channels[i].Order = i
	}
	return channels
}

// --- Helpers ---

func (m *CCTVManager) getDVR(id int64) (DVRConfig, error) {
	var d DVRConfig
	err := m.db.QueryRow(`SELECT id, name, addr, port, ext_addr, ext_port, username, password, refresh_rate, stream_quality, protocol FROM dvrs WHERE id=?`, id).
		Scan(&d.ID, &d.Name, &d.Addr, &d.Port, &d.ExtAddr, &d.ExtPort, &d.Username, &d.Password, &d.RefreshRate, &d.StreamQuality, &d.Protocol)
	if d.Protocol == "" {
		d.Protocol = "isapi"
	}
	return d, err
}

// Shutdown closes the database and releases resources with a timeout.
func (m *CCTVManager) Shutdown() {
	done := make(chan struct{})
	go func() {
		m.StopAllStreams()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		log.Println("[cctv] shutdown: stream cleanup timed out, forcing close")
	}
	if m.db != nil {
		m.db.Close()
	}
}
