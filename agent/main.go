package main

import (
	"crypto/rand"
	"fmt"
	"log"
	"math/big"
	"os"
	"path/filepath"
	"strings"
)

// Version is set at build time via ldflags.
var Version = "dev"

// logPath returns the log file path next to the config directory.
func logPath() string {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		home, _ := os.UserHomeDir()
		appData = filepath.Join(home, "AppData", "Roaming")
	}
	return filepath.Join(appData, "opsview-agent", "agent.log")
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--verify-install" {
		if !verifyInstallCodecs() {
			os.Exit(11)
		}
		verifyTray()
		return
	}
	// Set up file logging
	lp := logPath()
	os.MkdirAll(filepath.Dir(lp), 0755)
	logFile, err := os.OpenFile(lp, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err == nil {
		log.SetOutput(logFile)
		defer logFile.Close()
	}

	cfg := loadConfig()
	log.Printf("[agent] relay=%s profile=%d", cfg.RelayURL, cfg.Profile)
	cfg.SurvMgr = NewSurveillanceManager()
	defer cfg.SurvMgr.Shutdown()
	runTray(cfg)
}

// AgentConfig holds agent runtime settings.
type AgentConfig struct {
	RelayURL string
	PIN      string
	// AgentID identifies this agent/location to a multi-tenant relay. Empty =
	// the default agent (legacy single-site behavior).
	AgentID string
	// PublisherToken is the shared relay secret the agent presents to claim the
	// publisher slot. Sourced from RELAY_PUBLISHER_TOKEN (or AGENT_TOKEN).
	PublisherToken string
	Profile        int // 1080 or 720
	FPSMin         int
	FPSMax         int
	TileSize       int
}

// loadPublisherToken returns the shared relay publisher secret from the
// environment. Empty means the relay (which is fail-closed) will reject this
// agent — surfaced as a clear connect error.
func loadPublisherToken() string {
	if t := os.Getenv("RELAY_PUBLISHER_TOKEN"); t != "" {
		return t
	}
	return os.Getenv("AGENT_TOKEN")
}

// resolvePublisherToken returns the shared relay publisher secret, preferring
// the in-app setting (config.json, set via Settings) and falling back to the
// RELAY_PUBLISHER_TOKEN / AGENT_TOKEN environment variable when it is unset.
// Empty means the fail-closed relay will reject this agent.
func resolvePublisherToken(cfg Config) string {
	if t := strings.TrimSpace(cfg.PublisherToken); t != "" {
		return t
	}
	return loadPublisherToken()
}

func loadOrCreateAgentPIN() (string, error) {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		home, _ := os.UserHomeDir()
		appData = filepath.Join(home, "AppData", "Roaming")
	}
	pinPath := filepath.Join(appData, "opsview-agent", "agent_pin.txt")

	b, err := os.ReadFile(pinPath)
	if err == nil {
		pin := strings.TrimSpace(string(b))
		if len(pin) == 6 {
			return pin, nil
		}
	}

	// Generate 6-digit PIN
	pinInt, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	pin := fmt.Sprintf("%06d", pinInt.Int64())

	os.MkdirAll(filepath.Dir(pinPath), 0700)
	os.WriteFile(pinPath, []byte(pin+"\n"), 0600) // secret: owner-only
	return pin, nil
}
