package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestDashboardLoginHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	store, err := openAgentStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	cfg := cfgWithDash("dash-secret")
	cfg.Store = store
	mux := http.NewServeMux()
	NewHub(cfg).registerDashboard(mux)

	login := func(password string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/dashboard/api/login", strings.NewReader(`{"password":"`+password+`"}`))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	if w := login("wrong-secret"); w.Code != http.StatusUnauthorized {
		t.Fatalf("invalid login returned %d", w.Code)
	}
	w := login("dash-secret")
	if w.Code != http.StatusOK {
		t.Fatalf("valid login returned %d", w.Code)
	}
	cookie := w.Result().Cookies()[0]
	if _, err := store.db.Exec(`WITH RECURSIVE n(i) AS (
		SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < ?
	) INSERT INTO dashboard_login (time_ms, client_ip, outcome)
		SELECT i, '198.51.100.2', 'ip_denied' FROM n`, dashboardLoginHistoryLimit-1); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM dashboard_login`).Scan(&count); err != nil || count != dashboardLoginHistoryLimit {
		t.Fatalf("history retained %d events, err=%v", count, err)
	}
	reopened, err := openAgentStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.close()
	cfg.Store = reopened
	mux = http.NewServeMux()
	NewHub(cfg).registerDashboard(mux)

	r := httptest.NewRequest(http.MethodGet, "/dashboard/api/login-history", nil)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated history returned %d", w.Code)
	}
	r.AddCookie(cookie)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("history returned %d with headers %v", w.Code, w.Header())
	}
	var events []dashboardLoginEvent
	if err := json.NewDecoder(w.Body).Decode(&events); err != nil {
		t.Fatal(err)
	}
	if len(events) != dashboardLoginHistoryLimit || events[0].Outcome != "ip_denied" || events[len(events)-1].Outcome != "success" {
		t.Fatal("unexpected history order or retention")
	}
}
