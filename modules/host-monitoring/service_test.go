package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

type fakeHost struct {
	now       time.Time
	boot      time.Time
	units     map[string]map[string]string
	log       string
	rebootErr error
}

func newFakeHost(t *testing.T) (*fakeHost, *Service) {
	t.Helper()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	host := &fakeHost{
		now:       now,
		boot:      now.Add(-2 * time.Hour),
		units:     healthyUnits(now),
		rebootErr: os.ErrNotExist,
	}
	cfg, err := parseConfig(Config{ListenAddress: "10.13.0.12:5747"})
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	service := NewService(cfg)
	service.now = func() time.Time { return host.now }
	service.bootTime = func() (time.Time, error) { return host.boot, nil }
	service.runCommand = func(_ context.Context, _ string, args ...string) ([]byte, string, error) {
		unit := args[len(args)-1]
		properties, found := host.units[unit]
		if !found {
			return nil, "Unit not found", errors.New("exit status 1")
		}
		var output strings.Builder
		for key, value := range properties {
			fmt.Fprintf(&output, "%s=%s\n", key, value)
		}
		return []byte(output.String()), "", nil
	}
	service.readFile = func(path string) ([]byte, error) {
		if path == cfg.UpdateLogPath {
			if host.log == "" {
				return nil, os.ErrNotExist
			}
			return []byte(host.log), nil
		}
		return nil, os.ErrNotExist
	}
	service.stat = func(string) (os.FileInfo, error) {
		return nil, host.rebootErr
	}
	return host, service
}

func healthyUnits(now time.Time) map[string]map[string]string {
	next := now.Add(2 * time.Hour)
	trigger := now.Add(-30 * time.Minute)
	exit := trigger.Add(time.Minute)
	units := map[string]map[string]string{}
	for _, timer := range []string{"apt-daily.timer", "apt-daily-upgrade.timer"} {
		units[timer] = map[string]string{
			"LoadState":              "loaded",
			"UnitFileState":          "enabled",
			"ActiveState":            "active",
			"LastTriggerUSec":        unixTimestamp(trigger),
			"NextElapseUSecRealtime": unixTimestamp(next),
		}
	}
	for _, service := range []string{"apt-daily.service", "apt-daily-upgrade.service"} {
		units[service] = map[string]string{
			"LoadState":             "loaded",
			"ActiveState":           "inactive",
			"Result":                "success",
			"ExecMainStatus":        "0",
			"ExecMainExitTimestamp": unixTimestamp(exit),
		}
	}
	return units
}

func unixTimestamp(value time.Time) string {
	return "@" + strconv.FormatInt(value.Unix(), 10)
}

func TestHealthyChecks(t *testing.T) {
	host, service := newFakeHost(t)
	service.CheckOnce(context.Background())

	ok, body := service.AutoupdateStatus(host.now)
	if !ok || !strings.Contains(body, "ok:") {
		t.Fatalf("AutoupdateStatus = %v, %q", ok, body)
	}
	ok, body = service.RebootStatus(host.now)
	if !ok || !strings.Contains(body, "no reboot required") {
		t.Fatalf("RebootStatus = %v, %q", ok, body)
	}
}

func TestStatusBeforeFirstCheckReturns503(t *testing.T) {
	host, service := newFakeHost(t)
	ok, body := service.AutoupdateStatus(host.now)
	if ok || !strings.Contains(body, "not completed") {
		t.Fatalf("AutoupdateStatus = %v, %q", ok, body)
	}
}

func TestStaleCheckReturns503(t *testing.T) {
	host, service := newFakeHost(t)
	service.CheckOnce(context.Background())

	ok, body := service.AutoupdateStatus(host.now.Add(2 * time.Hour))
	if ok || !strings.Contains(body, "stale") {
		t.Fatalf("AutoupdateStatus = %v, %q", ok, body)
	}
}

func TestAutoupdateReportsTimerProblems(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(map[string]map[string]string, time.Time)
		want   string
	}{
		{
			name: "disabled timer",
			mutate: func(units map[string]map[string]string, _ time.Time) {
				units["apt-daily.timer"]["UnitFileState"] = "disabled"
			},
			want: "is disabled",
		},
		{
			name: "inactive timer",
			mutate: func(units map[string]map[string]string, _ time.Time) {
				units["apt-daily-upgrade.timer"]["ActiveState"] = "inactive"
			},
			want: "is inactive",
		},
		{
			name: "overdue timer",
			mutate: func(units map[string]map[string]string, now time.Time) {
				units["apt-daily.timer"]["NextElapseUSecRealtime"] = unixTimestamp(now.Add(-3 * time.Hour))
			},
			want: "overdue",
		},
		{
			name: "failed run",
			mutate: func(units map[string]map[string]string, _ time.Time) {
				units["apt-daily-upgrade.service"]["Result"] = "exit-code"
				units["apt-daily-upgrade.service"]["ExecMainStatus"] = "1"
			},
			want: "last run failed",
		},
		{
			name: "run did not complete",
			mutate: func(units map[string]map[string]string, now time.Time) {
				units["apt-daily-upgrade.timer"]["LastTriggerUSec"] = unixTimestamp(now.Add(-2 * time.Hour))
				units["apt-daily-upgrade.service"]["ExecMainExitTimestamp"] = "n/a"
				units["apt-daily-upgrade.service"]["ActiveState"] = "activating"
			},
			want: "has not completed",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			host, service := newFakeHost(t)
			test.mutate(host.units, host.now)
			service.CheckOnce(context.Background())

			ok, body := service.AutoupdateStatus(host.now)
			if ok || !strings.Contains(body, test.want) {
				t.Fatalf("AutoupdateStatus = %v, %q, want %q", ok, body, test.want)
			}
		})
	}
}

func TestTriggeredRunWithinGraceIsHealthy(t *testing.T) {
	host, service := newFakeHost(t)
	host.units["apt-daily-upgrade.timer"]["LastTriggerUSec"] = unixTimestamp(host.now.Add(-2 * time.Minute))
	host.units["apt-daily-upgrade.service"]["ExecMainExitTimestamp"] = "n/a"
	host.units["apt-daily-upgrade.service"]["ActiveState"] = "activating"
	service.CheckOnce(context.Background())

	ok, body := service.AutoupdateStatus(host.now)
	if !ok || !strings.Contains(body, "awaiting completion") {
		t.Fatalf("AutoupdateStatus = %v, %q", ok, body)
	}
}

func TestTriggerBeforeBootAwaitsNextRun(t *testing.T) {
	host, service := newFakeHost(t)
	host.units["apt-daily.timer"]["LastTriggerUSec"] = unixTimestamp(host.boot.Add(-time.Hour))
	host.units["apt-daily.service"]["ExecMainExitTimestamp"] = "n/a"
	service.CheckOnce(context.Background())

	ok, body := service.AutoupdateStatus(host.now)
	if !ok || !strings.Contains(body, "awaiting next run") {
		t.Fatalf("AutoupdateStatus = %v, %q", ok, body)
	}
}

func TestFailureIncludesLatestUpdateLogError(t *testing.T) {
	host, service := newFakeHost(t)
	host.units["apt-daily-upgrade.service"]["Result"] = "exit-code"
	host.units["apt-daily-upgrade.service"]["ExecMainStatus"] = "100"
	host.log = "2026-12-20 11:31:00,000 INFO Starting\n2026-12-20 11:31:05,000 ERROR Could not install package\n"
	service.CheckOnce(context.Background())

	ok, body := service.AutoupdateStatus(host.now)
	if ok || !strings.Contains(body, "ERROR Could not install package") {
		t.Fatalf("AutoupdateStatus = %v, %q", ok, body)
	}
}

func TestRebootRequiredIsImmediate(t *testing.T) {
	host, service := newFakeHost(t)
	host.rebootErr = nil
	service.CheckOnce(context.Background())

	ok, body := service.RebootStatus(host.now)
	if ok || !strings.Contains(body, "reboot required") {
		t.Fatalf("RebootStatus = %v, %q", ok, body)
	}
}

func TestHTTPHandler(t *testing.T) {
	host, service := newFakeHost(t)
	service.CheckOnce(context.Background())
	handler := service.Handler()

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/autoupdate", nil))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "ok:") {
		t.Fatalf("GET /autoupdate = %d, %q", recorder.Code, recorder.Body.String())
	}

	host.rebootErr = nil
	service.CheckOnce(context.Background())
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/reboot", nil))
	if recorder.Code != http.StatusServiceUnavailable || !strings.Contains(recorder.Body.String(), "reboot required") {
		t.Fatalf("GET /reboot = %d, %q", recorder.Code, recorder.Body.String())
	}

	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/autoupdate", nil))
	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /autoupdate = %d", recorder.Code)
	}
}
