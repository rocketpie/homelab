package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	checkStatusPending = "pending"
	checkStatusOK      = "ok"
	checkStatusError   = "error"
	maxErrorLength     = 300
)

type Document struct {
	SchemaVersion int            `json:"schemaVersion"`
	CheckedAt     string         `json:"checkedAt,omitempty"`
	Repos         []RepoSnapshot `json:"repos"`
}

type RepoSnapshot struct {
	Repo                     string `json:"repo"`
	LastSnapshot             string `json:"lastSnapshot,omitempty"`
	AgeSeconds               *int64 `json:"ageSeconds"`
	SnapshotCount            int    `json:"snapshotCount"`
	SizeBytes                int64  `json:"sizeBytes"`
	StaleWarningAfterSeconds int64  `json:"staleWarningAfterSeconds"`
	CheckStatus              string `json:"checkStatus"`
}

type repoState struct {
	config         repositoryConfig
	lastSnapshotAt time.Time
	hasSnapshot    bool
	snapshotCount  int
	sizeBytes      int64
	checkStatus    string
	lastError      string
}

type Service struct {
	config parsedConfig
	now    func() time.Time
	logf   func(string, ...any)

	mu        sync.RWMutex
	checkedAt time.Time
	repos     []repoState
}

func NewService(cfg parsedConfig) *Service {
	repos := make([]repoState, 0, len(cfg.Repositories))
	for _, repo := range cfg.Repositories {
		repos = append(repos, repoState{config: repo, checkStatus: checkStatusPending})
	}
	return &Service{
		config: cfg,
		now:    time.Now,
		logf:   log.Printf,
		repos:  repos,
	}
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

// CheckOnce checks every configured repository and atomically publishes the
// result. Failed checks preserve the last known snapshot data while marking
// the repository as errored.
func (s *Service) CheckOnce(ctx context.Context) {
	s.mu.RLock()
	previous := make([]repoState, len(s.repos))
	copy(previous, s.repos)
	s.mu.RUnlock()

	next := make([]repoState, len(previous))
	for index, old := range previous {
		next[index] = old
		result := s.checkRepository(ctx, old.config)
		if result.err != nil {
			next[index].checkStatus = checkStatusError
			next[index].lastError = condenseError(result.err.Error())
			continue
		}
		next[index].checkStatus = checkStatusOK
		next[index].lastError = ""
		next[index].hasSnapshot = result.hasSnapshot
		next[index].lastSnapshotAt = result.lastSnapshotAt
		next[index].snapshotCount = result.snapshotCount
		next[index].sizeBytes = result.sizeBytes
	}

	s.mu.Lock()
	s.repos = next
	s.checkedAt = s.now().UTC()
	s.mu.Unlock()
}

type checkResult struct {
	hasSnapshot    bool
	lastSnapshotAt time.Time
	snapshotCount  int
	sizeBytes      int64
	err            error
}

func (s *Service) checkRepository(parent context.Context, repo repositoryConfig) checkResult {
	password, err := readPasswordEnvFile(repo.PasswordEnvFile)
	if err != nil {
		return checkResult{err: fmt.Errorf("read password env file: %w", err)}
	}

	ctx, cancel := context.WithTimeout(parent, s.config.CommandTimeout)
	defer cancel()

	stdout, stderr, err := runRestic(ctx, s.config.ResticBinary, password,
		"--no-lock", "--no-cache", "-r", repo.LocalPath, "snapshots", "--json")
	if err != nil {
		return checkResult{err: fmt.Errorf("restic snapshots failed: %w%s", err, formatStderr(stderr))}
	}

	var snapshots []struct {
		ID   string `json:"id"`
		Time string `json:"time"`
	}
	if len(bytes.TrimSpace(stdout)) > 0 {
		if err := json.Unmarshal(stdout, &snapshots); err != nil {
			return checkResult{err: fmt.Errorf("parse restic snapshots output: %w", err)}
		}
	}
	if len(snapshots) == 0 {
		return checkResult{hasSnapshot: false, snapshotCount: 0}
	}

	var latest time.Time
	var latestID string
	for _, snapshot := range snapshots {
		snapshotTime, err := time.Parse(time.RFC3339Nano, snapshot.Time)
		if err != nil {
			return checkResult{err: fmt.Errorf("parse snapshot time: %w", err)}
		}
		if snapshotTime.After(latest) {
			latest = snapshotTime
			latestID = snapshot.ID
		}
	}

	sizeBytes := int64(0)
	if latestID != "" {
		sizeBytes = s.snapshotSize(ctx, repo, password, latestID)
	}
	return checkResult{
		hasSnapshot:    true,
		lastSnapshotAt: latest.UTC(),
		snapshotCount:  len(snapshots),
		sizeBytes:      sizeBytes,
	}
}

func (s *Service) snapshotSize(ctx context.Context, repo repositoryConfig, password, snapshotID string) int64 {
	stdout, stderr, err := runRestic(ctx, s.config.ResticBinary, password,
		"--no-lock", "--no-cache", "-r", repo.LocalPath,
		"stats", "--json", "--mode", "raw-data", snapshotID)
	if err != nil {
		s.logf("restic stats failed for %s: %v%s", repo.Repo, err, formatStderr(stderr))
		return 0
	}
	var stats struct {
		TotalSize int64 `json:"total_size"`
	}
	if err := json.Unmarshal(stdout, &stats); err != nil {
		s.logf("parse restic stats output for %s: %v", repo.Repo, err)
		return 0
	}
	if stats.TotalSize < 0 {
		return 0
	}
	return stats.TotalSize
}

func runRestic(ctx context.Context, binary, password string, args ...string) ([]byte, string, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = append(os.Environ(), "RESTIC_PASSWORD="+password)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		err = errors.New("timed out")
	}
	return stdout.Bytes(), stderr.String(), err
}

func readPasswordEnvFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, value, found := strings.Cut(line, "=")
		if !found || strings.TrimSpace(key) != "RESTIC_PASSWORD" {
			continue
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return "", errors.New("RESTIC_PASSWORD is empty")
		}
		return value, nil
	}
	return "", errors.New("RESTIC_PASSWORD is missing")
}

func condenseError(message string) string {
	message = strings.Join(strings.Fields(message), " ")
	if len(message) > maxErrorLength {
		message = message[:maxErrorLength] + "..."
	}
	return message
}

func formatStderr(stderr string) string {
	message := condenseError(stderr)
	if message == "" {
		return ""
	}
	return ": " + message
}

func (s *Service) Document(now time.Time) Document {
	s.mu.RLock()
	defer s.mu.RUnlock()

	document := Document{
		SchemaVersion: 1,
		Repos:         make([]RepoSnapshot, 0, len(s.repos)),
	}
	if !s.checkedAt.IsZero() {
		document.CheckedAt = s.checkedAt.UTC().Format(time.RFC3339)
	}

	for _, repo := range s.repos {
		snapshot := RepoSnapshot{
			Repo:                     repo.config.Repo,
			SnapshotCount:            repo.snapshotCount,
			SizeBytes:                repo.sizeBytes,
			StaleWarningAfterSeconds: int64(repo.config.StaleWarningAfter / time.Second),
			CheckStatus:              repo.checkStatus,
		}
		if repo.hasSnapshot {
			snapshot.LastSnapshot = repo.lastSnapshotAt.UTC().Format(time.RFC3339)
			age := int64(now.UTC().Sub(repo.lastSnapshotAt).Seconds())
			if age < 0 {
				age = 0
			}
			snapshot.AgeSeconds = &age
		}
		document.Repos = append(document.Repos, snapshot)
	}
	return document
}

func (s *Service) RunStatus(now time.Time) (bool, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.checkedAt.IsZero() {
		return false, "backup check not completed yet\n"
	}

	var problems []string
	for _, repo := range s.repos {
		if repo.checkStatus == checkStatusOK {
			continue
		}
		detail := repo.checkStatus
		if repo.lastError != "" {
			detail = repo.lastError
		}
		problems = append(problems, fmt.Sprintf("%s: %s", repo.config.Repo, detail))
	}

	age := now.Sub(s.checkedAt)
	if age < 0 {
		age = 0
	}
	if age > s.config.CheckMaxAge {
		return false, fmt.Sprintf("backup check stale:\nlast completed: %s ago (max %s)\n",
			formatAge(age), formatAge(s.config.CheckMaxAge))
	}
	if len(problems) > 0 {
		return false, "backup checks failed:\n" + strings.Join(problems, "\n") + "\n"
	}
	return true, fmt.Sprintf("ok: all %d repositories checked at %s\n",
		len(s.repos), s.checkedAt.UTC().Format(time.RFC3339))
}

func (s *Service) FreshStatus(now time.Time) (bool, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.checkedAt.IsZero() {
		return false, "backup check not completed yet\n"
	}

	var problems []string
	for _, repo := range s.repos {
		if repo.checkStatus != checkStatusOK {
			detail := repo.checkStatus
			if repo.lastError != "" {
				detail = repo.lastError
			}
			problems = append(problems, fmt.Sprintf("%s: check failed: %s", repo.config.Repo, detail))
			continue
		}
		if !repo.hasSnapshot {
			problems = append(problems, fmt.Sprintf("%s: no snapshots", repo.config.Repo))
			continue
		}
		age := now.Sub(repo.lastSnapshotAt)
		if age < 0 {
			age = 0
		}
		if age > repo.config.StaleWarningAfter {
			problems = append(problems, fmt.Sprintf("%s: %s (max %s)",
				repo.config.Repo, formatAge(age), formatAge(repo.config.StaleWarningAfter)))
		}
	}
	if len(problems) > 0 {
		return false, "backup freshness failed:\n" + strings.Join(problems, "\n") + "\n"
	}
	return true, fmt.Sprintf("ok: all %d repositories within backup age limits\n", len(s.repos))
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

func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /backups.json", s.handleDocument)
	mux.HandleFunc("GET /backup/run", s.handleRun)
	mux.HandleFunc("GET /backup/fresh", s.handleFresh)
	return mux
}

func (s *Service) handleDocument(w http.ResponseWriter, _ *http.Request) {
	document := s.Document(s.now())
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(append(data, '\n'))
}

func (s *Service) handleRun(w http.ResponseWriter, _ *http.Request) {
	ok, body := s.RunStatus(s.now())
	writeTextResponse(w, ok, body)
}

func (s *Service) handleFresh(w http.ResponseWriter, _ *http.Request) {
	ok, body := s.FreshStatus(s.now())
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
