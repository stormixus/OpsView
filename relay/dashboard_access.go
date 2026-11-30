package main

import (
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"strings"
)

func parseDashboardIPList(value string) ([]netip.Prefix, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	var prefixes []netip.Prefix
	for _, entry := range strings.Split(value, ",") {
		entry = strings.TrimSpace(entry)
		if ip, err := netip.ParseAddr(entry); err == nil && ip.Zone() == "" {
			ip = ip.Unmap()
			prefixes = append(prefixes, netip.PrefixFrom(ip, ip.BitLen()))
			continue
		}
		prefix, err := netip.ParsePrefix(entry)
		if err != nil {
			return nil, fmt.Errorf("invalid IP address or CIDR %q", entry)
		}
		if prefix.Addr().Is4In6() {
			if prefix.Bits() < 96 {
				return nil, fmt.Errorf("invalid IPv4-mapped CIDR %q", entry)
			}
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	return prefixes, nil
}

func dashboardIPInList(ip netip.Addr, prefixes []netip.Prefix) bool {
	for _, prefix := range prefixes {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}

// Only a configured Cloudflare Tunnel peer may supply the visitor IP.
func (h *Hub) dashboardClientIP(r *http.Request) netip.Addr {
	ip, _ := netip.ParseAddr(clientIP(r.RemoteAddr))
	ip = ip.WithZone("").Unmap()
	if !dashboardIPInList(ip, h.cfg.DashboardTrustedProxies) {
		return ip
	}
	values := r.Header.Values("CF-Connecting-IP")
	if len(values) == 1 {
		if visitor, err := netip.ParseAddr(strings.TrimSpace(values[0])); err == nil && visitor.Zone() == "" {
			return visitor.Unmap()
		}
	}
	return netip.Addr{}
}

func (h *Hub) dashboardAccess(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := h.dashboardClientIP(r)
		if !ip.IsValid() || (len(h.cfg.DashboardAllowedIPs) > 0 && !dashboardIPInList(ip, h.cfg.DashboardAllowedIPs)) {
			if r.Method == http.MethodPost && r.URL.Path == "/dashboard/api/login" {
				logDashboardLogin(r, ip, "ip_denied")
			}
			w.Header().Set("Cache-Control", "private, no-store")
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if len(h.cfg.DashboardAllowedIPs) > 0 {
			w.Header().Set("Cache-Control", "private, no-store")
			w.Header().Set("CDN-Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func logDashboardLogin(r *http.Request, ip netip.Addr, outcome string) {
	log.Printf("[relay] dashboard_login outcome=%s client_ip=%q peer=%q", outcome, ip, r.RemoteAddr)
}
