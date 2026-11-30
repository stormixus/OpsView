package main

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDashboardAccess(t *testing.T) {
	cfg := cfgWithDash("dash-secret")
	var err error
	cfg.DashboardAllowedIPs, err = parseDashboardIPList("203.0.113.42, 2001:db8:1::/48")
	if err != nil {
		t.Fatal(err)
	}
	cfg.DashboardTrustedProxies, err = parseDashboardIPList("192.0.2.10")
	if err != nil {
		t.Fatal(err)
	}
	h := NewHub(cfg)
	mux := http.NewServeMux()
	h.registerDashboard(mux)

	for _, tc := range []struct {
		name, path, peer string
		forwarded        []string
		status           int
	}{
		{"IPv4", "/dashboard", "203.0.113.42:5000", nil, 200},
		{"mapped IPv4", "/dashboard/", "[::ffff:203.0.113.42]:5000", nil, 200},
		{"IPv6 CIDR", "/dashboard/", "[2001:db8:1::4]:5000", nil, 200},
		{"trusted Cloudflare", "/dashboard/assets/app.js", "192.0.2.10:5000", []string{"203.0.113.42"}, 200},
		{"untrusted header", "/dashboard", "198.51.100.5:5000", []string{"203.0.113.42"}, 403},
		{"missing header", "/dashboard", "192.0.2.10:5000", nil, 403},
		{"duplicate header", "/dashboard", "192.0.2.10:5000", []string{"203.0.113.42", "203.0.113.42"}, 403},
		{"invalid header", "/dashboard", "192.0.2.10:5000", []string{"203.0.113.42, 198.51.100.5"}, 403},
		{"blocked wall", "/dashboard/wall", "198.51.100.5:5000", nil, 403},
		{"blocked asset", "/dashboard/assets/app.js", "198.51.100.5:5000", nil, 403},
		{"blocked API", "/dashboard/api/state", "198.51.100.5:5000", nil, 403},
		{"blocked dashboard WebSocket route", "/dashboard/api/live-grid-ws", "198.51.100.5:5000", nil, 403},
		{"normal API authentication", "/dashboard/api/state", "203.0.113.42:5000", nil, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tc.path, nil)
			r.RemoteAddr = tc.peer
			for _, value := range tc.forwarded {
				r.Header.Add("CF-Connecting-IP", value)
			}
			if tc.status == http.StatusForbidden {
				r.AddCookie(&http.Cookie{Name: dashboardCookieName, Value: signSession(cfg.DashboardToken, time.Now().Add(time.Hour))})
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			if w.Code != tc.status || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
				t.Fatalf("status=%d, cache=%q; want %d and no-store", w.Code, w.Header().Get("Cache-Control"), tc.status)
			}
		})
	}
	if _, err := parseDashboardIPList("203.0.113.42,bad-entry"); err == nil {
		t.Fatal("invalid allowlist entries must be rejected")
	}
}

func TestDashboardLoginAuditAndLimiter(t *testing.T) {
	cfg := cfgWithDash("dash-secret")
	cfg.DashboardAllowedIPs, _ = parseDashboardIPList("203.0.113.0/24")
	cfg.DashboardTrustedProxies, _ = parseDashboardIPList("192.0.2.10")
	h := NewHub(cfg)
	mux := http.NewServeMux()
	h.registerDashboard(mux)

	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previous) })

	login := func(visitor, body string, want int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/dashboard/api/login", strings.NewReader(body))
		r.RemoteAddr = "192.0.2.10:5000"
		r.Header.Set("CF-Connecting-IP", visitor)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("login from %s: status=%d want %d", visitor, w.Code, want)
		}
	}
	for i := 0; i < h.pinLimiter.maxFails; i++ {
		h.pinLimiter.recordFailure("192.0.2.10")
		h.pinLimiter.recordFailure("203.0.113.43")
	}
	login("203.0.113.42", "malformed body", http.StatusBadRequest)
	for i := 0; i < h.dashLimiter.maxFails; i++ {
		login("203.0.113.42", `{"password":"wrong-secret"}`, http.StatusUnauthorized)
	}
	login("203.0.113.42", `{"password":"dash-secret"}`, http.StatusTooManyRequests)
	login("203.0.113.43", `{"password":"dash-secret"}`, http.StatusOK)
	login("198.51.100.5", `{"password":"dash-secret"}`, http.StatusForbidden)
	logs := output.String()
	for _, event := range []string{
		`outcome=invalid_request client_ip="203.0.113.42"`,
		`outcome=invalid_password client_ip="203.0.113.42"`,
		`outcome=rate_limited client_ip="203.0.113.42"`,
		`outcome=success client_ip="203.0.113.43"`,
		`outcome=ip_denied client_ip="198.51.100.5"`,
	} {
		if !strings.Contains(logs, event+` peer="192.0.2.10:5000"`) {
			t.Errorf("missing audit event %s", event)
		}
	}
	for _, secret := range []string{"dash-secret", "wrong-secret", "malformed body"} {
		if strings.Contains(logs, secret) {
			t.Error("login audit contains request body data")
		}
	}
}
