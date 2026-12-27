package kuma

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

const sampleMetrics = `# HELP monitor_status Monitor Status (1 = UP, 0= DOWN, 2= PENDING, 3= MAINTENANCE)
# TYPE monitor_status gauge
monitor_status{monitor_name="host/gateway1",monitor_type="http",monitor_hostname="gateway1"} 1
monitor_status{monitor_name="host/gateway1/caddy",monitor_type="http"} 0
monitor_status{monitor_name="host/gateway1/uptime-kuma",monitor_type="http"} 2
monitor_status{monitor_name="host/gateway1/restic-client",monitor_type="push"} 3
monitor_status{monitor_name="dns/resolver",monitor_type="dns"} 1
monitor_response_time{monitor_name="host/gateway1"} 42
monitor_uptime_ratio{monitor_name="host/gateway1",window="1d"} 0.9995
monitor_uptime_ratio{monitor_name="host/gateway1",window="30d"} 0.5
monitor_status{monitor_name="host/escaped\"name"} 1
`

func TestParseMetrics(t *testing.T) {
	monitors, err := ParseMetrics([]byte(sampleMetrics))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	index := map[string]Monitor{}
	for _, monitor := range monitors {
		index[monitor.Name] = monitor
	}

	cases := map[string]string{
		"host/gateway1":               StatusUp,
		"host/gateway1/caddy":         StatusDown,
		"host/gateway1/uptime-kuma":   StatusPending,
		"host/gateway1/restic-client": StatusMaintenance,
		"dns/resolver":                StatusUp,
	}
	for name, expected := range cases {
		if index[name].Status != expected {
			t.Fatalf("%s status = %q, want %q", name, index[name].Status, expected)
		}
	}

	gateway := index["host/gateway1"]
	if gateway.ResponseTimeMs == nil || *gateway.ResponseTimeMs != 42 {
		t.Fatalf("response time: %+v", gateway.ResponseTimeMs)
	}
	if gateway.Uptime1d == nil || *gateway.Uptime1d != 0.9995 {
		t.Fatalf("1d uptime: %+v", gateway.Uptime1d)
	}
	if _, ok := index[`host/escaped"name`]; !ok {
		t.Fatal("escaped label value was not parsed")
	}
}

func TestClientUsesBasicAuthAndCaches(t *testing.T) {
	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		username, password, ok := r.BasicAuth()
		if !ok || username != "api" || password != "secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		atomic.AddInt32(&hits, 1)
		fmt.Fprint(w, sampleMetrics)
	}))
	defer server.Close()

	client := New(server.URL+"/", "secret", "")
	first, err := client.Monitors(context.Background())
	if err != nil {
		t.Fatalf("first fetch: %v", err)
	}
	second, err := client.Monitors(context.Background())
	if err != nil {
		t.Fatalf("second fetch: %v", err)
	}

	if len(first) != len(second) || len(first) == 0 {
		t.Fatalf("unexpected monitor lists: %d %d", len(first), len(second))
	}
	if hits != 1 {
		t.Fatalf("expected the cache to avoid a second request, got %d requests", hits)
	}
}

func TestClientReportsBadStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	client := New(server.URL, "wrong", "api")
	if _, err := client.Monitors(context.Background()); err == nil {
		t.Fatal("expected an error for HTTP 401")
	}
}
