package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/evolution"
)

func setupEvolutionAPITest(t *testing.T) (*Handler, *http.ServeMux, string, string, string) {
	t.Helper()
	configPath, cleanup := setupOAuthTestEnv(t)
	t.Cleanup(cleanup)

	workspace := t.TempDir()
	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	cfg.Agents.Defaults.Workspace = workspace
	cfg.Evolution = config.EvolutionConfig{
		Enabled:         true,
		Mode:            "draft",
		ColdPathTrigger: "manual",
	}
	if err := config.SaveConfig(configPath, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	skillPath := filepath.Join(workspace, "skills", "demo", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillPath), 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	orig := "---\nname: demo\ndescription: demo skill\n---\n# Demo\n\nOriginal.\n"
	if err := os.WriteFile(skillPath, []byte(orig), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	applier := evolution.NewApplier(
		evolution.NewPaths(workspace, cfg.Evolution.StateDir),
		func() time.Time { return time.Unix(1700000500, 0).UTC() },
	)
	draft := evolution.SkillDraft{
		ID:              "draft-api-1",
		WorkspaceID:     workspace,
		TargetSkillName: "demo",
		ChangeKind:      evolution.ChangeKindAppend,
		HumanSummary:    "add tip",
		BodyOrPatch:     "## Tip\nAdded.\n",
	}
	if err := applier.ApplyDraft(context.Background(), workspace, draft); err != nil {
		t.Fatalf("ApplyDraft: %v", err)
	}
	backups, err := applier.ListBackups(workspace, "demo")
	if err != nil || len(backups) != 1 {
		t.Fatalf("ListBackups: %v len=%d", err, len(backups))
	}

	h := NewHandler(configPath)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	return h, mux, workspace, backups[0].BackupID, orig
}

func TestEvolutionAPI_StatusBackupsPreviewAndRollbackConfirm(t *testing.T) {
	_, mux, workspace, backupID, orig := setupEvolutionAPITest(t)

	// GET /api/evolution/status
	req := httptest.NewRequest(http.MethodGet, "/api/evolution/status", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status HTTP %d: %s", rec.Code, rec.Body.String())
	}

	// GET /api/evolution/backups?skill=demo
	req = httptest.NewRequest(http.MethodGet, "/api/evolution/backups?skill=demo", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("backups HTTP %d: %s", rec.Code, rec.Body.String())
	}

	// POST /api/evolution/rollback/preview
	previewBody, _ := json.Marshal(map[string]string{
		"skill_name": "demo",
		"backup_id":  backupID,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/evolution/rollback/preview", bytes.NewReader(previewBody))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview HTTP %d: %s", rec.Code, rec.Body.String())
	}

	// POST /api/evolution/rollback with confirm=false must fail with 400.
	denyBody, _ := json.Marshal(map[string]any{
		"skill_name": "demo",
		"backup_id":  backupID,
		"confirm":    false,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/evolution/rollback", bytes.NewReader(denyBody))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when confirm=false, got HTTP %d: %s", rec.Code, rec.Body.String())
	}

	// Simulate drift and verify confirm=true without force returns 409 Conflict.
	skillPath := filepath.Join(workspace, "skills", "demo", "SKILL.md")
	if err := os.WriteFile(skillPath, []byte(orig+"\nManual drift.\n"), 0o600); err != nil {
		t.Fatalf("WriteFile drift: %v", err)
	}
	noForceBody, _ := json.Marshal(map[string]any{
		"skill_name": "demo",
		"backup_id":  backupID,
		"confirm":    true,
		"force":      false,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/evolution/rollback", bytes.NewReader(noForceBody))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for drifted rollback without force, got HTTP %d: %s", rec.Code, rec.Body.String())
	}

	// confirm=true with force=true succeeds and restores original content.
	forceBody, _ := json.Marshal(map[string]any{
		"skill_name": "demo",
		"backup_id":  backupID,
		"confirm":    true,
		"force":      true,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/evolution/rollback", bytes.NewReader(forceBody))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for forced rollback, got HTTP %d: %s", rec.Code, rec.Body.String())
	}
	got, err := os.ReadFile(skillPath)
	if err != nil {
		t.Fatalf("ReadFile restored: %v", err)
	}
	if string(got) != orig {
		t.Fatalf("restored content mismatch:\ngot:\n%s\nwant:\n%s", string(got), orig)
	}
}
