package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testPassword = "very-secret"

func writeFakeRestic(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
if [ "$RESTIC_PASSWORD" != "` + testPassword + `" ]; then
  echo "bad password" >&2
  exit 8
fi
path=""
previous=""
for arg in "$@"; do
  if [ "$previous" = "-r" ]; then
    path="$arg"
  fi
  previous="$arg"
done
case " $* " in
  *" stats "*)
    echo '{"total_size":12345}'
    exit 0
    ;;
  *" snapshots --json "*)
    case "$path" in
      /repo-bad)
        echo "restic exploded" >&2
        exit 1
        ;;
      /repo-empty)
        echo "[]"
        ;;
      /repo-stale)
        echo '[{"id":"stale1","time":"2026-01-01T00:00:00Z"}]'
        ;;
      *)
        echo '[{"id":"old1","time":"2026-01-01T00:00:00Z"},{"id":"new2","time":"2026-01-02T00:00:00Z"}]'
        ;;
    esac
    exit 0
    ;;
esac
echo "unexpected args: $*" >&2
exit 2
`
	path := filepath.Join(dir, "restic")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func writePasswordFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "repo.env")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func testConfig(t *testing.T, resticPath string, repos ...RepoConfig) parsedConfig {
	t.Helper()
	cfg, err := parseConfig(Config{
		ListenAddress:  "127.0.0.1:5747",
		CheckInterval:  "15m",
		CheckMaxAge:    "6h",
		CommandTimeout: "30s",
		ResticBinary:   resticPath,
		Repositories:   repos,
	})
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	return cfg
}

func testRepo(name, localPath, envFile, staleAfter string) RepoConfig {
	return RepoConfig{
		Repo:              name,
		LocalPath:         localPath,
		PasswordEnvFile:   envFile,
		StaleWarningAfter: staleAfter,
	}
}

func serviceAt(cfg parsedConfig, now time.Time) *Service {
	service := NewService(cfg)
	service.now = func() time.Time { return now }
	service.logf = func(string, ...any) {}
	return service
}

func TestCheckOnceBuildsDocumentAndEndpoints(t *testing.T) {
	now := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	restic := writeFakeRestic(t)
	env := writePasswordFile(t, "RESTIC_PASSWORD="+testPassword+"\n")
	cfg := testConfig(t, restic,
		testRepo("dockerhost2/immich", "/repo-good", env, "2d"),
	)
	service := serviceAt(cfg, now)
	service.CheckOnce(context.Background())

	document := service.Document(now)
	if document.SchemaVersion != 1 || document.CheckedAt != "2026-01-03T00:00:00Z" {
		t.Fatalf("unexpected document header: %+v", document)
	}
	if len(document.Repos) != 1 {
		t.Fatalf("unexpected repos: %+v", document.Repos)
	}
	repo := document.Repos[0]
	if repo.Repo != "dockerhost2/immich" || repo.SnapshotCount != 2 || repo.SizeBytes != 12345 ||
		repo.CheckStatus != "ok" || repo.LastSnapshot != "2026-01-02T00:00:00Z" {
		t.Fatalf("unexpected repo document: %+v", repo)
	}
	if repo.AgeSeconds == nil || *repo.AgeSeconds != 86400 {
		t.Fatalf("unexpected age: %+v", repo.AgeSeconds)
	}
	if repo.StaleWarningAfterSeconds != 172800 {
		t.Fatalf("unexpected threshold: %d", repo.StaleWarningAfterSeconds)
	}

	handler := service.Handler()
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/backups.json", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("document status %d", response.Code)
	}
	var decoded Document
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode document: %v", err)
	}
	if len(decoded.Repos) != 1 || decoded.Repos[0].Repo != "dockerhost2/immich" {
		t.Fatalf("unexpected HTTP document: %+v", decoded)
	}
	if strings.Contains(response.Body.String(), testPassword) {
		t.Fatal("document leaked the repository password")
	}

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/backup/run", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("run status %d body %s", response.Code, response.Body.String())
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/backup/fresh", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("fresh status %d body %s", response.Code, response.Body.String())
	}
}

func TestFreshReportsStaleAndMissingSnapshots(t *testing.T) {
	now := time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC)
	restic := writeFakeRestic(t)
	env := writePasswordFile(t, "RESTIC_PASSWORD="+testPassword+"\n")
	cfg := testConfig(t, restic,
		testRepo("dockerhost2/immich", "/repo-good", env, "2d"),
		testRepo("lc3win/documents", "/repo-stale", env, "2d"),
		testRepo("lc3win/scans", "/repo-empty", env, "7d"),
	)
	service := serviceAt(cfg, now)
	service.CheckOnce(context.Background())

	ok, body := service.FreshStatus(now)
	if ok {
		t.Fatalf("fresh unexpectedly ok: %s", body)
	}
	for _, expected := range []string{
		"backup freshness failed:",
		"lc3win/documents: 3d (max 2d)",
		"lc3win/scans: no snapshots",
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("body missing %q: %s", expected, body)
		}
	}
	if strings.Contains(body, "dockerhost2/immich") {
		t.Fatalf("healthy repo listed in body: %s", body)
	}

	response := httptest.NewRecorder()
	service.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/backup/fresh", nil))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("fresh status %d", response.Code)
	}
}

func TestFailedCheckMarksRunAndFreshDown(t *testing.T) {
	now := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	restic := writeFakeRestic(t)
	env := writePasswordFile(t, "RESTIC_PASSWORD="+testPassword+"\n")
	cfg := testConfig(t, restic,
		testRepo("dockerhost2/immich", "/repo-bad", env, "2d"),
	)
	service := serviceAt(cfg, now)
	service.CheckOnce(context.Background())

	ok, runBody := service.RunStatus(now)
	if ok || !strings.Contains(runBody, "dockerhost2/immich") || !strings.Contains(runBody, "restic exploded") {
		t.Fatalf("unexpected run status: %v %q", ok, runBody)
	}
	ok, freshBody := service.FreshStatus(now)
	if ok || !strings.Contains(freshBody, "dockerhost2/immich: check failed:") {
		t.Fatalf("unexpected fresh status: %v %q", ok, freshBody)
	}
}

func TestRunStatusDetectsStaleCheckerAndPendingState(t *testing.T) {
	now := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	restic := writeFakeRestic(t)
	env := writePasswordFile(t, "RESTIC_PASSWORD="+testPassword+"\n")
	cfg := testConfig(t, restic,
		testRepo("dockerhost2/immich", "/repo-good", env, "2d"),
	)

	service := serviceAt(cfg, now)
	ok, body := service.RunStatus(now)
	if ok || !strings.Contains(body, "not completed yet") {
		t.Fatalf("unexpected pending run status: %v %q", ok, body)
	}
	if doc := service.Document(now); doc.CheckedAt != "" || doc.Repos[0].CheckStatus != checkStatusPending {
		t.Fatalf("unexpected pending document: %+v", doc)
	}

	service.CheckOnce(context.Background())
	ok, body = service.RunStatus(now.Add(7 * time.Hour))
	if ok || !strings.Contains(body, "backup check stale:") || !strings.Contains(body, "max 6h") {
		t.Fatalf("unexpected stale run status: %v %q", ok, body)
	}
}

func writeFakeSystemctl(t *testing.T, output string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "systemctl")
	script := "#!/bin/sh\ncat <<'EOF'\n" + output + "\nEOF\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRcloneStatusReportsSuccessStaleFailureAndMissing(t *testing.T) {
	now := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	restic := writeFakeRestic(t)
	env := writePasswordFile(t, "RESTIC_PASSWORD="+testPassword+"\n")
	cfg := testConfig(t, restic, testRepo("dockerhost2/immich", "/repo-good", env, "2d"))
	cfg.Rclone = rcloneConfig{Service: "rclone-sync.service", StaleAfter: 48 * time.Hour}

	successAt := time.Date(2026, 1, 2, 21, 0, 0, 0, time.UTC)
	cfg.SystemctlBinary = writeFakeSystemctl(t,
		"LoadState=loaded\nResult=success\nExecMainStatus=0\nExecMainExitTimestamp=@"+strconv.FormatInt(successAt.Unix(), 10))
	service := serviceAt(cfg, now)
	ok, body := service.RcloneStatus(now)
	if !ok || !strings.Contains(body, "rclone sync succeeded 3h ago (max 2d)") {
		t.Fatalf("unexpected success status: %v %q", ok, body)
	}

	response := httptest.NewRecorder()
	service.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/backup/rclone", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("rclone endpoint status %d body %s", response.Code, response.Body.String())
	}

	ok, body = service.RcloneStatus(now.Add(50 * time.Hour))
	if ok || !strings.Contains(body, "rclone sync stale:") || !strings.Contains(body, "max 2d") {
		t.Fatalf("unexpected stale status: %v %q", ok, body)
	}

	cfg.SystemctlBinary = writeFakeSystemctl(t,
		"LoadState=loaded\nResult=exit-code\nExecMainStatus=1\nExecMainExitTimestamp=@"+strconv.FormatInt(successAt.Unix(), 10))
	service = serviceAt(cfg, now)
	ok, body = service.RcloneStatus(now)
	if ok || !strings.Contains(body, "rclone sync failed:") || !strings.Contains(body, "exit 1") {
		t.Fatalf("unexpected failure status: %v %q", ok, body)
	}

	cfg.SystemctlBinary = writeFakeSystemctl(t, "LoadState=loaded\nResult=\nExecMainStatus=\nExecMainExitTimestamp=n/a")
	service = serviceAt(cfg, now)
	ok, body = service.RcloneStatus(now)
	if ok || !strings.Contains(body, "has not completed yet") {
		t.Fatalf("unexpected not-run status: %v %q", ok, body)
	}

	cfg.SystemctlBinary = writeFakeSystemctl(t, "LoadState=not-found\nResult=\nExecMainStatus=\nExecMainExitTimestamp=")
	service = serviceAt(cfg, now)
	ok, body = service.RcloneStatus(now)
	if ok || !strings.Contains(body, "service not found") {
		t.Fatalf("unexpected missing-service status: %v %q", ok, body)
	}
}

func TestMissingPasswordFileReportsCheckError(t *testing.T) {
	now := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	restic := writeFakeRestic(t)
	env := writePasswordFile(t, "OTHER=value\n")
	cfg := testConfig(t, restic,
		testRepo("dockerhost2/immich", "/repo-good", env, "2d"),
	)
	service := serviceAt(cfg, now)
	service.CheckOnce(context.Background())

	ok, body := service.RunStatus(now)
	if ok || !strings.Contains(body, "RESTIC_PASSWORD is missing") {
		t.Fatalf("unexpected password failure body: %v %q", ok, body)
	}
}
