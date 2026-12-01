package main

import (
	"encoding/json"
	"log"
	"net/http"
	"net/netip"
	"time"
)

const dashboardLoginHistoryLimit = 200

type dashboardLoginEvent struct {
	Time     time.Time `json:"time"`
	ClientIP string    `json:"client_ip"`
	Outcome  string    `json:"outcome"`
}

func (h *Hub) logDashboardLogin(r *http.Request, ip netip.Addr, outcome string) {
	log.Printf("[relay] dashboard_login outcome=%s client_ip=%q peer=%q", outcome, ip, r.RemoteAddr)
	if h.cfg.Store == nil {
		return
	}
	client := ""
	if ip.IsValid() {
		client = ip.String()
	}
	if _, err := h.cfg.Store.db.Exec(`INSERT INTO dashboard_login (time_ms, client_ip, outcome)
		VALUES (?, ?, ?)`, time.Now().UnixMilli(), client, outcome); err != nil {
		log.Printf("[relay] save dashboard login history: %v", err)
	}
}

func (h *Hub) handleDashboardLoginHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !h.authedDashboard(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.cfg.Store == nil {
		http.Error(w, "login history requires RELAY_DB", http.StatusServiceUnavailable)
		return
	}
	rows, err := h.cfg.Store.db.QueryContext(r.Context(), `SELECT time_ms, client_ip, outcome
		FROM dashboard_login ORDER BY id DESC LIMIT ?`, dashboardLoginHistoryLimit)
	if err != nil {
		http.Error(w, "login history unavailable", http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	events := make([]dashboardLoginEvent, 0)
	for rows.Next() {
		var event dashboardLoginEvent
		var timestamp int64
		if err := rows.Scan(&timestamp, &event.ClientIP, &event.Outcome); err != nil {
			http.Error(w, "login history unavailable", http.StatusInternalServerError)
			return
		}
		event.Time = time.UnixMilli(timestamp).UTC()
		events = append(events, event)
	}
	if rows.Err() != nil {
		http.Error(w, "login history unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(events)
}
