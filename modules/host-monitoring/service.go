package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxErrorLength = 300
	procStatPath   = "/proc/stat"
)

var systemctlProperties = []string{
	"--property=LoadState",
	"--property=UnitFileState",
	"--property=ActiveState",
	"--property=SubState",
	"--property=LastTriggerUSec",
	"--property=NextElapseUSecRealtime",
	"--property=Result",
	"--property=ExecMainStatus",
	"--property=ExecMainExitTimestamp",
}

type checkResult struct {
	ok   bool
	body string
}

type pairResult struct {
	ok          bool
	message     string
	logRelevant bool
}

type Service struct {
	config parsedConfig
	now    func() time.Time
	logf   func(string, ...any)

	bootTime   func() (time.Time, error)
	runCommand func(ctx context.Context, name string, args ...string) ([]byte, string, error)
	readFile   func(string) ([]byte, error)
	stat       func(string) (os.FileInfo, error)

	mu         sync.RWMutex
	checkedAt  time.Time
	autoupdate checkResult
	reboot     checkResult
}

func NewService(cfg parsedConfig) *Service {
	return &Service{
		config:     cfg,
		now:        time.Now,
		logf:       log.Printf,
		bootTime:   readBootTime,
		runCommand: defaultRunCommand,
		readFile:   os.ReadFile,
		stat:       os.Stat,
	}
}

func defaultRunCommand(ctx context.Context, name string, args ...string) ([]byte, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		err = errors.New("timed out")
	}
	return stdout.Bytes(), stderr.String(), err
}

func readBootTime() (time.Time, error) {
	data, err := os.ReadFile(procStatPath)
	if err != nil {
		return time.Time{}, fmt.Errorf("read boot time: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[0] != "btime" {
			continue
		}
		seconds, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || seconds <= 0 {
			return time.Time{}, errors.New("parse boot time: invalid btime")
		}
		return time.Unix(seconds, 0).UTC(), nil
	}
	return time.Time{}, errors.New("parse boot time: btime not found")
}

// RunChecks performs an immediate check and then repeats on the configured
// interval until the context is cancelled.
func (s *Service) RunChecks(ctx context.Context) {
	s.CheckOnce(ctx)
	ticker := time.NewTicker(s.config.CheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.CheckOnce(ctx)
		}
	}
}

func (s *Service) CheckOnce(ctx context.Context) {
	now := s.now().UTC()
	autoupdate := s.checkAutoupdate(ctx, now)
	reboot := s.checkReboot()

	s.mu.Lock()
	s.autoupdate = autoupdate
	s.reboot = reboot
	s.checkedAt = now
	s.mu.Unlock()
}

func (s *Service) checkAutoupdate(ctx context.Context, now time.Time) checkResult {
	bootTime, err := s.bootTime()
	if err != nil {
		return checkResult{body: fmt.Sprintf("automatic updates status unavailable: %v\n", err)}
	}

	var problems []string
	var successes []string
	logRelevant := false
	for _, timer := range s.config.Timers {
		result := s.checkTimerPair(ctx, timer, now, bootTime)
		if result.ok {
			successes = append(successes, fmt.Sprintf("%s: %s", timer.Name, result.message))
			continue
		}
		problems = append(problems, fmt.Sprintf("%s: %s", timer.Name, result.message))
		if result.logRelevant {
			logRelevant = true
		}
	}

	if len(problems) > 0 {
		body := "automatic updates failed:\n- " + strings.Join(problems, "\n- ") + "\n"
		if logRelevant {
			if detail := s.lastUpdateLogError(); detail != "" {
				body += "latest update log error: " + detail + "\n"
			}
		}
		return checkResult{body: body}
	}
	return checkResult{
		ok:   true,
		body: fmt.Sprintf("ok: %s\n", strings.Join(successes, "; ")),
	}
}

func (s *Service) checkTimerPair(ctx context.Context, timer timerConfig, now, bootTime time.Time) pairResult {
	timerProps, err := s.showUnit(ctx, timer.Timer)
	if err != nil {
		return pairResult{message: fmt.Sprintf("query timer %s: %v", timer.Timer, err)}
	}
	if loadState := valueOr(timerProps["LoadState"], "unknown"); loadState != "loaded" {
		return pairResult{message: fmt.Sprintf("timer %s is %s", timer.Timer, loadState)}
	}
	unitFileState := valueOr(timerProps["UnitFileState"], "unknown")
	if unitFileState != "enabled" && unitFileState != "enabled-runtime" {
		return pairResult{message: fmt.Sprintf("timer %s is %s", timer.Timer, unitFileState)}
	}
	if activeState := valueOr(timerProps["ActiveState"], "unknown"); activeState != "active" {
		return pairResult{message: fmt.Sprintf("timer %s is %s", timer.Timer, activeState)}
	}

	nextRun, err := parseRequiredSystemdTimestamp(timerProps["NextElapseUSecRealtime"])
	if err != nil {
		return pairResult{message: fmt.Sprintf("timer %s has no usable next run: %v", timer.Timer, err)}
	}
	if now.After(nextRun.Add(s.config.OverdueGrace)) {
		return pairResult{message: fmt.Sprintf("timer %s is overdue: next run was scheduled for %s",
			timer.Timer, nextRun.UTC().Format(time.RFC3339))}
	}

	lastTrigger, err := parseOptionalSystemdTimestamp(timerProps["LastTriggerUSec"])
	if err != nil {
		return pairResult{message: fmt.Sprintf("timer %s has an invalid last trigger: %v", timer.Timer, err)}
	}

	serviceProps, err := s.showUnit(ctx, timer.Service)
	if err != nil {
		return pairResult{message: fmt.Sprintf("query service %s: %v", timer.Service, err)}
	}
	if loadState := valueOr(serviceProps["LoadState"], "unknown"); loadState != "loaded" {
		return pairResult{message: fmt.Sprintf("service %s is %s", timer.Service, loadState)}
	}

	if lastTrigger.IsZero() || lastTrigger.Before(bootTime) {
		return pairResult{
			ok:      true,
			message: fmt.Sprintf("timer active, awaiting next run at %s", nextRun.UTC().Format(time.RFC3339)),
		}
	}

	exitAt, err := parseOptionalSystemdTimestamp(serviceProps["ExecMainExitTimestamp"])
	if err != nil {
		return pairResult{message: fmt.Sprintf("service %s has an invalid exit time: %v", timer.Service, err)}
	}
	if !exitAt.IsZero() && !exitAt.Before(lastTrigger) {
		result := valueOr(serviceProps["Result"], "unknown")
		exitStatus := valueOr(serviceProps["ExecMainStatus"], "unknown")
		if result == "success" && exitStatus == "0" {
			age := now.Sub(exitAt)
			if age < 0 {
				age = 0
			}
			return pairResult{
				ok:      true,
				message: fmt.Sprintf("last run succeeded %s ago", formatAge(age)),
			}
		}
		return pairResult{
			logRelevant: true,
			message: fmt.Sprintf("last run failed at %s (result %s, exit %s)",
				exitAt.UTC().Format(time.RFC3339), result, exitStatus),
		}
	}

	elapsed := now.Sub(lastTrigger)
	if elapsed < 0 {
		elapsed = 0
	}
	serviceState := valueOr(serviceProps["ActiveState"], "unknown")
	if elapsed <= s.config.RunGrace {
		return pairResult{
			ok: true,
			message: fmt.Sprintf("run triggered %s ago, awaiting completion (service %s)",
				formatAge(elapsed), serviceState),
		}
	}
	return pairResult{
		logRelevant: true,
		message: fmt.Sprintf("run triggered %s ago has not completed within %s (service %s)",
			formatAge(elapsed), formatAge(s.config.RunGrace), serviceState),
	}
}

func (s *Service) showUnit(parent context.Context, unit string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(parent, s.config.CommandTimeout)
	defer cancel()

	args := append([]string{"show", "--timestamp=unix"}, systemctlProperties...)
	args = append(args, unit)
	stdout, stderr, err := s.runCommand(ctx, s.config.SystemctlBinary, args...)
	if err != nil {
		message := condenseError(stderr)
		if message != "" {
			message = ": " + message
		}
		return nil, fmt.Errorf("%v%s", err, message)
	}

	properties := make(map[string]string)
	for _, line := range strings.Split(string(stdout), "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if found {
			properties[key] = value
		}
	}
	return properties, nil
}

func (s *Service) lastUpdateLogError() string {
	data, err := s.readFile(s.config.UpdateLogPath)
	if err != nil {
		return ""
	}
	lines := strings.Split(string(data), "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		line := strings.TrimSpace(lines[index])
		if line == "" || !isUpdateLogError(line) {
			continue
		}
		return condenseError(line)
	}
	return ""
}

func isUpdateLogError(line string) bool {
	if strings.HasPrefix(line, "ERROR") || strings.HasPrefix(line, "CRITICAL") {
		return true
	}
	return strings.Contains(line, " ERROR ") || strings.Contains(line, " CRITICAL ")
}

func (s *Service) checkReboot() checkResult {
	_, err := s.stat(s.config.RebootRequiredFile)
	if err == nil {
		return checkResult{body: fmt.Sprintf("reboot required: %s exists\n", s.config.RebootRequiredFile)}
	}
	if errors.Is(err, os.ErrNotExist) {
		return checkResult{ok: true, body: "ok: no reboot required\n"}
	}
	return checkResult{body: fmt.Sprintf("reboot status unavailable: %v\n", err)}
}

func parseSystemdTimestamp(value string) (time.Time, error) {
	value = strings.TrimPrefix(strings.TrimSpace(value), "@")
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		return time.Unix(seconds, 0).UTC(), nil
	}
	if floating, err := strconv.ParseFloat(value, 64); err == nil {
		seconds := int64(floating)
		nanoseconds := int64((floating - float64(seconds)) * float64(time.Second))
		return time.Unix(seconds, nanoseconds).UTC(), nil
	}
	layouts := []string{
		time.RFC3339Nano,
		"Mon 2006-01-02 15:04:05 MST",
		"Mon 2006-01-02 15:04:05 -0700",
		"2006-01-02 15:04:05 MST",
		"2006-01-02 15:04:05 -0700",
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, errors.New("invalid systemd timestamp")
}

func parseOptionalSystemdTimestamp(value string) (time.Time, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || trimmed == "n/a" || trimmed == "0" {
		return time.Time{}, nil
	}
	return parseSystemdTimestamp(trimmed)
}

func parseRequiredSystemdTimestamp(value string) (time.Time, error) {
	parsed, err := parseOptionalSystemdTimestamp(value)
	if err != nil {
		return time.Time{}, err
	}
	if parsed.IsZero() {
		return time.Time{}, errors.New("timestamp is missing")
	}
	return parsed, nil
}

func condenseError(message string) string {
	message = strings.Join(strings.Fields(message), " ")
	if len(message) > maxErrorLength {
		message = message[:maxErrorLength] + "..."
	}
	return message
}

func valueOr(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func formatAge(duration time.Duration) string {
	if duration < 0 {
		duration = 0
	}
	if duration < time.Minute {
		return fmt.Sprintf("%ds", int64(duration/time.Second))
	}
	if duration < time.Hour {
		return fmt.Sprintf("%dm", int64(duration/time.Minute))
	}
	hours := int64(duration / time.Hour)
	if hours%24 == 0 {
		return fmt.Sprintf("%dd", hours/24)
	}
	return fmt.Sprintf("%dh", hours)
}

func (s *Service) AutoupdateStatus(now time.Time) (bool, string) {
	return s.status(true, now)
}

func (s *Service) RebootStatus(now time.Time) (bool, string) {
	return s.status(false, now)
}

func (s *Service) status(autoupdate bool, now time.Time) (bool, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.checkedAt.IsZero() {
		return false, "host status check not completed yet\n"
	}
	age := now.Sub(s.checkedAt)
	if age < 0 {
		age = 0
	}
	if age > s.config.CheckMaxAge {
		return false, fmt.Sprintf("host status check stale:\nlast completed: %s ago (max %s)\n",
			formatAge(age), formatAge(s.config.CheckMaxAge))
	}
	result := s.reboot
	if autoupdate {
		result = s.autoupdate
	}
	return result.ok, result.body
}

func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /autoupdate", s.handleAutoupdate)
	mux.HandleFunc("GET /reboot", s.handleReboot)
	return mux
}

func (s *Service) handleAutoupdate(w http.ResponseWriter, _ *http.Request) {
	ok, body := s.AutoupdateStatus(s.now())
	writeTextResponse(w, ok, body)
}

func (s *Service) handleReboot(w http.ResponseWriter, _ *http.Request) {
	ok, body := s.RebootStatus(s.now())
	writeTextResponse(w, ok, body)
}

func writeTextResponse(w http.ResponseWriter, ok bool, body string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	status := http.StatusOK
	if !ok {
		status = http.StatusServiceUnavailable
	}
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}
