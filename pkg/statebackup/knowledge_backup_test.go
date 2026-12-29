package statebackup

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

func TestFullBackupKnowledgeExclusionAndDocPreservation(t *testing.T) {
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	workspace := filepath.Join(home, "workspace")

	files := map[string]string{
		"knowledge/rag.db":                 "sqlite-index",
		"knowledge/rag.db-wal":             "wal-bytes",
		"knowledge/rag.db-shm":             "shm-bytes",
		"knowledge/.locks/knowledge.lock":  "lock-bytes",
		"knowledge/docs/manifest.json":     `{"version":1,"docs":[]}`,
		"knowledge/docs/doc_1/handbook.md": "# Handbook\nKeep this source document.\n",
		"knowledge/docs/doc_2/rag.db.md":   "# Not the DB\nKeep docs even with rag.db in name.\n",
		"custom-kb/my.db":                  "custom-sqlite-index",
		"custom-kb/my.db-wal":              "custom-wal",
		"custom-kb/my.db-shm":              "custom-shm",
		"sessions/chat.jsonl":              `{"role":"user","content":"hi"}` + "\n",
	}
	for rel, content := range files {
		full := filepath.Join(workspace, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	configPath := filepath.Join(home, "config.json")
	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.Workspace = workspace
	cfg.Tools.Knowledge.DBPath = "custom-kb/my.db"
	if err := config.SaveConfig(configPath, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	info, err := CreateFullBackup(context.Background(), BackupOptions{
		Home:       home,
		ConfigPath: configPath,
		Workspace:  workspace,
		Retention:  2,
	})
	if err != nil {
		t.Fatalf("CreateFullBackup: %v", err)
	}
	manifest, err := VerifyArchive(filepath.Join(home, "backups", info.Name))
	if err != nil {
		t.Fatalf("VerifyArchive: %v", err)
	}

	archived := make(map[string]bool, len(manifest.Files))
	for _, f := range manifest.Files {
		archived[f.Path] = true
	}

	for _, wantPresent := range []string{
		"workspace/knowledge/docs/manifest.json",
		"workspace/knowledge/docs/doc_1/handbook.md",
		"workspace/knowledge/docs/doc_2/rag.db.md",
	} {
		if !archived[wantPresent] {
			t.Fatalf("expected %s to be preserved in full backup", wantPresent)
		}
	}

	for _, wantExcluded := range []string{
		"workspace/knowledge/rag.db",
		"workspace/knowledge/rag.db-wal",
		"workspace/knowledge/rag.db-shm",
		"workspace/knowledge/.locks/knowledge.lock",
		"workspace/custom-kb/my.db",
		"workspace/custom-kb/my.db-wal",
		"workspace/custom-kb/my.db-shm",
	} {
		if archived[wantExcluded] {
			t.Fatalf("expected %s to be excluded from full backup", wantExcluded)
		}
	}
}
