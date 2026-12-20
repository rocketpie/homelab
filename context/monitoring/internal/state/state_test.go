package state

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMissingSnapshotsAreAbsentNotErrors(t *testing.T) {
	result := Read(t.TempDir(), time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))

	if result.SchemaVersion != 1 {
		t.Fatalf("unexpected schema version: %d", result.SchemaVersion)
	}
	if result.ReadAt != "2026-01-02T03:04:05Z" {
		t.Fatalf("unexpected read time: %s", result.ReadAt)
	}
	if len(result.Documents) != 0 || len(result.Errors) != 0 {
		t.Fatalf("unexpected state: %+v", result)
	}
	if len(result.Contracts) != 4 {
		t.Fatalf("expected four contracts, got %d", len(result.Contracts))
	}
}

func TestValidDocumentIsLoaded(t *testing.T) {
	dir := t.TempDir()
	data := `{"schemaVersion":1,"generatedAt":"2026-01-01T00:00:00Z","repos":[{"repo":"dockerhost2/immich"}]}`
	if err := os.WriteFile(filepath.Join(dir, "backups.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}

	result := Read(dir, time.Now())
	raw, ok := result.Documents["backups"]
	if !ok {
		t.Fatal("backups document not loaded")
	}
	var parsed struct {
		Repos []struct {
			Repo string `json:"repo"`
		} `json:"repos"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Repos) != 1 {
		t.Fatalf("unexpected document: %v %+v", err, parsed)
	}
	if len(result.Errors) != 0 {
		t.Fatalf("unexpected errors: %+v", result.Errors)
	}
}

func TestDeclaredInventoryVersionIsLoaded(t *testing.T) {
	dir := t.TempDir()
	data := `{"schemaVersion":2,"generatedAt":"2026-01-01T00:00:00Z","commit":"6454dbb","hosts":[]}`
	if err := os.WriteFile(filepath.Join(dir, "inventory.declared.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}

	result := Read(dir, time.Now())
	if _, ok := result.Documents["inventoryDeclared"]; !ok {
		t.Fatalf("declared inventory document not loaded: %+v", result.Errors)
	}
	if len(result.Errors) != 0 {
		t.Fatalf("unexpected errors: %+v", result.Errors)
	}
}

func TestRemoteBackupsDocumentIsFetchedWithoutLocalFile(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/backups.json" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"schemaVersion":1,"checkedAt":"2026-01-01T00:00:00Z","repos":[{"repo":"dockerhost2/immich"}]}`))
	}))
	defer server.Close()

	result := ReadWithBackupsURL(context.Background(), t.TempDir(), server.URL+"/backups.json", server.Client(), time.Now())
	if _, ok := result.Documents["backups"]; !ok {
		t.Fatalf("remote backups document not loaded: %+v", result.Errors)
	}
	if len(result.Errors) != 0 {
		t.Fatalf("unexpected errors: %+v", result.Errors)
	}
}

func TestRemoteBackupsFailureIsReportedWithoutLeakingURL(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	address := server.URL + "/secret/internal/path"
	server.Close()

	result := ReadWithBackupsURL(context.Background(), t.TempDir(), address, server.Client(), time.Now())
	if _, ok := result.Documents["backups"]; ok {
		t.Fatal("unavailable remote document was accepted")
	}
	if len(result.Errors) != 1 || result.Errors[0].File != "backups.json" {
		t.Fatalf("unexpected errors: %+v", result.Errors)
	}
	if strings.Contains(result.Errors[0].Error, server.URL) || strings.Contains(result.Errors[0].Error, "secret") {
		t.Fatalf("error leaked the remote URL: %+v", result.Errors[0])
	}
}

func TestUnsupportedVersionsAndInvalidJSONAreReported(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "security.json"), []byte(`{"schemaVersion":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "inventory.declared.json"), []byte(`{not json`), 0o600); err != nil {
		t.Fatal(err)
	}

	result := Read(dir, time.Now())
	if _, ok := result.Documents["security"]; ok {
		t.Fatal("unsupported version was accepted")
	}
	if _, ok := result.Documents["inventoryDeclared"]; ok {
		t.Fatal("invalid JSON was accepted")
	}
	files := map[string]bool{}
	for _, item := range result.Errors {
		files[item.File] = true
	}
	if !files["security.json"] || !files["inventory.declared.json"] {
		t.Fatalf("missing expected errors: %+v", result.Errors)
	}
	if strings.Contains(strings.Join([]string{result.Errors[0].File, result.Errors[0].Error}, " "), dir) {
		t.Fatal("error leaked a filesystem path")
	}
}
