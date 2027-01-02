package main

import (
	"errors"
	"net/url"
	"strings"
)

type panelAction struct {
	Action, Address, Site string
	Quality               int
	Auto                  bool
}

func (a panelAction) apply(cfg Config) (Config, error) {
	address := strings.TrimSpace(a.Address)
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "ws" && u.Scheme != "wss") || isPlaintextPublicRelay(address) || (a.Quality != 720 && a.Quality != 1080) || strings.ContainsAny(a.Site, "/\\\r\n") || len(a.Site) > 128 {
		return cfg, errors.New("invalid settings")
	}
	cfg.RelayURL = address
	cfg.AgentID = strings.TrimSpace(a.Site)
	cfg.Profile = a.Quality
	cfg.AutoStart = a.Auto
	return cfg, nil
}
