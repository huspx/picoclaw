package api

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

func TestBackupSettingsAPI_RedactionPreserveAndClear(t *testing.T) {
	t.Setenv("PICOCLAW_HOME", t.TempDir())
	h, cfgPath := newMemoryTestHandler(t)
	mux := http.NewServeMux()
	h.registerBackupRoutes(mux)
	h.registerMemoryRoutes(mux)

	// Reject sync_full without encryption.
	rec := doJSON(t, mux, http.MethodPut, "/api/backup/settings", map[string]any{
		"remote": map[string]any{
			"enabled":   true,
			"provider":  "webdav",
			"sync_full": true,
			"webdav":    map[string]any{"url": "https://dav.example.com"},
		},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unencrypted full sync, got %d: %s", rec.Code, rec.Body.String())
	}

	// Reject sync_memory without encryption.
	rec = doJSON(t, mux, http.MethodPut, "/api/backup/settings", map[string]any{
		"remote": map[string]any{
			"enabled":     true,
			"provider":    "webdav",
			"sync_memory": true,
			"webdav":      map[string]any{"url": "https://dav.example.com"},
		},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unencrypted memory sync, got %d: %s", rec.Code, rec.Body.String())
	}

	// Save valid encrypted webdav + s3 settings.
	rec = doJSON(t, mux, http.MethodPut, "/api/backup/settings", map[string]any{
		"encryption": map[string]any{
			"enabled":    true,
			"kdf":        "argon2id",
			"passphrase": "backup-secret-passphrase",
		},
		"remote": map[string]any{
			"enabled":     true,
			"provider":    "webdav",
			"sync_memory": true,
			"sync_full":   true,
			"retention":   6,
			"auto_sync":   true,
			"webdav": map[string]any{
				"url":      "https://dav.example.com",
				"username": "alice",
				"password": "webdav-secret-password",
			},
			"s3": map[string]any{
				"bucket":            "demo-bucket",
				"access_key_id":     "AKIATEST",
				"secret_access_key": "s3-secret-value",
			},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/backup/settings failed: %d %s", rec.Code, rec.Body.String())
	}

	// Verify GET never returns plaintext secrets.
	rec = doJSON(t, mux, http.MethodGet, "/api/backup/settings", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/backup/settings failed: %d %s", rec.Code, rec.Body.String())
	}
	rawResp := rec.Body.String()
	for _, secret := range []string{"backup-secret-passphrase", "webdav-secret-password", "s3-secret-value"} {
		if strings.Contains(rawResp, secret) {
			t.Fatalf("GET response leaked secret %q", secret)
		}
	}
	var got backupSettingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode GET response: %v", err)
	}
	if !got.Encryption.HasPassphrase || !got.Remote.WebDAV.HasPassword || !got.Remote.S3.HasSecretAccessKey {
		t.Fatalf("expected all has_* flags true: %+v", got)
	}
	defaultResp := buildBackupSettingsResponse(config.DefaultConfig())
	if defaultResp.SyncState.SkippedPlaintext == nil || len(defaultResp.SyncState.SkippedPlaintext) != 0 {
		t.Fatalf("expected non-nil empty skipped_plaintext slice, got: %#v", defaultResp.SyncState.SkippedPlaintext)
	}

	// Verify config.json does not contain plaintext secrets.
	cfgBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"backup-secret-passphrase", "webdav-secret-password", "s3-secret-value"} {
		if strings.Contains(string(cfgBytes), secret) {
			t.Fatalf("config.json leaked secret %q", secret)
		}
	}

	// Updating memory settings must not touch backup secrets.
	rec = doJSON(t, mux, http.MethodPut, "/api/memory/settings", map[string]any{
		"budget_tokens": 1500,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/memory/settings failed: %d %s", rec.Code, rec.Body.String())
	}
	loaded, err := config.LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Backup.Encryption.Passphrase.String() != "backup-secret-passphrase" {
		t.Fatalf("backup passphrase changed after memory settings update")
	}

	// Empty secrets preserve existing credentials; explicit clear removes them.
	rec = doJSON(t, mux, http.MethodPut, "/api/backup/settings", map[string]any{
		"remote": map[string]any{
			"enabled":     true,
			"provider":    "webdav",
			"sync_memory": true,
			"sync_full":   true,
			"retention":   6,
			"auto_sync":   false,
			"webdav": map[string]any{
				"url":            "https://dav.example.com",
				"username":       "alice",
				"clear_password": true,
			},
			"s3": map[string]any{
				"bucket":                  "demo-bucket",
				"access_key_id":           "AKIATEST",
				"clear_secret_access_key": true,
			},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT clear secrets failed: %d %s", rec.Code, rec.Body.String())
	}
	var after backupSettingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &after); err != nil {
		t.Fatal(err)
	}
	if !after.Encryption.HasPassphrase {
		t.Fatal("passphrase should be preserved when omitted")
	}
	if after.Remote.WebDAV.HasPassword || after.Remote.S3.HasSecretAccessKey {
		t.Fatalf("expected cleared flags false: %+v", after.Remote)
	}
}

func TestBackupRemotePullRejectsTraversal(t *testing.T) {
	t.Setenv("PICOCLAW_HOME", t.TempDir())
	h, _ := newMemoryTestHandler(t)
	mux := http.NewServeMux()
	h.registerBackupRoutes(mux)

	rec := doJSON(t, mux, http.MethodPost, "/api/backup/remote/pull", map[string]any{
		"name": "../evil.tar.gz.enc",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for traversal name, got %d: %s", rec.Code, rec.Body.String())
	}
}
