package evolution_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/evolution"
)

type blockingPatternClusterer struct {
	started chan struct{}
	release chan struct{}
}

func (c *blockingPatternClusterer) BuildPatterns(
	ctx context.Context,
	_ string,
	_ []evolution.LearningRecord,
	_ []evolution.LearningRecord,
) ([]evolution.LearningRecord, []string, error) {
	select {
	case c.started <- struct{}{}:
	default:
	}
	select {
	case <-c.release:
		return nil, nil, nil
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
}

func sha256Of(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestApplier_CreateBackupPreviewAndRollback(t *testing.T) {
	workspace := t.TempDir()
	now := time.Unix(1700000000, 0).UTC()
	paths := evolution.NewPaths(workspace, "")
	applier := evolution.NewApplier(paths, func() time.Time { return now })

	draft := evolution.SkillDraft{
		ID:              "draft-create-1",
		WorkspaceID:     workspace,
		SourceRecordID:  "rule-1",
		TargetSkillName: "weather-helper",
		DraftType:       evolution.DraftTypeShortcut,
		ChangeKind:      evolution.ChangeKindCreate,
		HumanSummary:    "weather helper",
		BodyOrPatch:     "---\nname: weather-helper\ndescription: weather helper\n---\n# Weather Helper\n\nUse native query.\n",
		Status:          evolution.DraftStatusAccepted,
	}

	if err := applier.ApplyDraft(context.Background(), workspace, draft); err != nil {
		t.Fatalf("ApplyDraft create: %v", err)
	}

	backups, err := applier.ListBackups(workspace, "weather-helper")
	if err != nil {
		t.Fatalf("ListBackups: %v", err)
	}
	if len(backups) != 1 {
		t.Fatalf("len(backups) = %d, want 1", len(backups))
	}
	b := backups[0]
	if b.HadOriginal {
		t.Fatal("expected had_original=false for create backup")
	}
	if b.Source != "apply" || b.ChangeKind != evolution.ChangeKindCreate || b.DraftID != "draft-create-1" {
		t.Fatalf("unexpected backup meta: %+v", b)
	}
	if b.PostSHA256 == "" {
		t.Fatal("expected non-empty post_sha256")
	}

	preview, err := applier.PreviewRollback(workspace, "weather-helper", "")
	if err != nil {
		t.Fatalf("PreviewRollback: %v", err)
	}
	if preview.Action != evolution.RollbackActionDeleteCreated || preview.Drifted {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	if !strings.Contains(preview.DiffPreview, "# Weather Helper") {
		t.Fatalf("expected diff preview to include created heading, got:\n%s", preview.DiffPreview)
	}

	result, err := applier.RollbackSkill(context.Background(), workspace, "weather-helper", "", false)
	if err != nil {
		t.Fatalf("RollbackSkill create: %v", err)
	}
	if result.Action != evolution.RollbackActionDeleteCreated || result.PreRollbackBackupID == "" {
		t.Fatalf("unexpected rollback result: %+v", result)
	}

	skillPath := filepath.Join(workspace, "skills", "weather-helper", "SKILL.md")
	if _, statErr := os.Stat(skillPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected created SKILL.md to be removed, stat err = %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Dir(skillPath)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected empty skill dir to be removed, stat err = %v", statErr)
	}

	profile, err := evolution.NewStore(paths).LoadProfile("weather-helper")
	if err != nil {
		t.Fatalf("LoadProfile: %v", err)
	}
	if profile.Status != evolution.SkillStatusDeleted || len(profile.VersionHistory) != 1 {
		t.Fatalf("unexpected profile after rollback: %+v", profile)
	}
	entry := profile.VersionHistory[0]
	if entry.Action != "rollback" || !entry.Rollback || entry.BackupID != b.BackupID {
		t.Fatalf("unexpected version entry: %+v", entry)
	}
}

func TestApplier_ModifyBackupDriftDetectionAndForceRollback(t *testing.T) {
	workspace := t.TempDir()
	now := time.Unix(1700000100, 0).UTC()
	paths := evolution.NewPaths(workspace, "")
	applier := evolution.NewApplier(paths, func() time.Time { return now })

	skillPath := filepath.Join(workspace, "skills", "notes", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillPath), 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	original := "---\nname: notes\ndescription: notes skill\n---\n# Notes\n\nOriginal line.\n"
	if err := os.WriteFile(skillPath, []byte(original), 0o600); err != nil {
		t.Fatalf("WriteFile original: %v", err)
	}

	draft := evolution.SkillDraft{
		ID:              "draft-append-1",
		WorkspaceID:     workspace,
		SourceRecordID:  "rule-2",
		TargetSkillName: "notes",
		DraftType:       evolution.DraftTypeWorkflow,
		ChangeKind:      evolution.ChangeKindAppend,
		HumanSummary:    "append learned step",
		BodyOrPatch:     "## Learned Step\nCheck index first.\n",
		Status:          evolution.DraftStatusAccepted,
	}
	if err := applier.ApplyDraft(context.Background(), workspace, draft); err != nil {
		t.Fatalf("ApplyDraft append: %v", err)
	}

	backups, err := applier.ListBackups(workspace, "notes")
	if err != nil {
		t.Fatalf("ListBackups: %v", err)
	}
	if len(backups) != 1 || !backups[0].HadOriginal {
		t.Fatalf("unexpected backups: %+v", backups)
	}
	applyBackup := backups[0]
	if applyBackup.PreSHA256 != sha256Of([]byte(original)) {
		t.Fatalf("pre_sha256 mismatch: got %q", applyBackup.PreSHA256)
	}

	// Simulate manual edit after apply to trigger drift protection.
	driftedBody := original + "\n## Manual Edit\nUser tweak.\n"
	if err := os.WriteFile(skillPath, []byte(driftedBody), 0o600); err != nil {
		t.Fatalf("WriteFile drifted: %v", err)
	}

	preview, err := applier.PreviewRollback(workspace, "notes", applyBackup.BackupID)
	if err != nil {
		t.Fatalf("PreviewRollback drifted: %v", err)
	}
	if !preview.Drifted || preview.Action != evolution.RollbackActionRestore {
		t.Fatalf("unexpected drifted preview: %+v", preview)
	}

	if _, err := applier.RollbackSkill(
		context.Background(),
		workspace,
		"notes",
		applyBackup.BackupID,
		false,
	); !errors.Is(err, evolution.ErrRollbackDrifted) {
		t.Fatalf("expected ErrRollbackDrifted, got %v", err)
	}

	result, err := applier.RollbackSkill(context.Background(), workspace, "notes", applyBackup.BackupID, true)
	if err != nil {
		t.Fatalf("RollbackSkill force=true: %v", err)
	}
	if !result.Drifted || !result.Forced {
		t.Fatalf("expected drifted=true forced=true, got %+v", result)
	}

	restored, err := os.ReadFile(skillPath)
	if err != nil {
		t.Fatalf("ReadFile restored: %v", err)
	}
	if string(restored) != original {
		t.Fatalf("restored content mismatch:\ngot:\n%s\nwant:\n%s", string(restored), original)
	}

	allBackups, err := applier.ListBackups(workspace, "notes")
	if err != nil {
		t.Fatalf("ListBackups after rollback: %v", err)
	}
	if len(allBackups) != 2 {
		t.Fatalf("expected apply + pre-rollback backups, got %d", len(allBackups))
	}
	hasPreRollback := false
	for _, item := range allBackups {
		if item.Source == "pre-rollback" {
			hasPreRollback = true
		}
	}
	if !hasPreRollback {
		t.Fatalf("expected pre-rollback backup in %+v", allBackups)
	}
}

func TestApplier_LegacyBackupWithoutMetaIsCompatible(t *testing.T) {
	workspace := t.TempDir()
	paths := evolution.NewPaths(workspace, "")
	applier := evolution.NewApplier(paths, func() time.Time { return time.Unix(1700000200, 0).UTC() })

	// Create a legacy backup directory with only SKILL.md and no meta.json.
	// Use a scoped directory matching ListBackups by performing an initial apply,
	// then deleting its meta.json.
	skillPath := filepath.Join(workspace, "skills", "legacy-skill", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillPath), 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	original := "---\nname: legacy-skill\ndescription: legacy desc\n---\n# Legacy\n\nV1.\n"
	if err := os.WriteFile(skillPath, []byte(original), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	draft := evolution.SkillDraft{
		ID:              "draft-legacy",
		WorkspaceID:     workspace,
		TargetSkillName: "legacy-skill",
		ChangeKind:      evolution.ChangeKindAppend,
		HumanSummary:    "v2",
		BodyOrPatch:     "## Added\nV2.\n",
	}
	if err := applier.ApplyDraft(context.Background(), workspace, draft); err != nil {
		t.Fatalf("ApplyDraft: %v", err)
	}
	backups, err := applier.ListBackups(workspace, "legacy-skill")
	if err != nil || len(backups) != 1 {
		t.Fatalf("ListBackups: %v len=%d", err, len(backups))
	}

	// Find and remove meta.json inside the backup folder.
	err = filepath.WalkDir(paths.BackupsDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() && d.Name() == "meta.json" {
			return os.Remove(path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("remove meta.json: %v", err)
	}

	legacyList, err := applier.ListBackups(workspace, "legacy-skill")
	if err != nil {
		t.Fatalf("ListBackups legacy: %v", err)
	}
	if len(legacyList) != 1 || legacyList[0].Source != "legacy" || !legacyList[0].HadOriginal {
		t.Fatalf("unexpected legacy backup list: %+v", legacyList)
	}

	if _, err := applier.RollbackSkill(
		context.Background(),
		workspace,
		"legacy-skill",
		legacyList[0].BackupID,
		false,
	); err != nil {
		t.Fatalf("RollbackSkill legacy: %v", err)
	}
	got, err := os.ReadFile(skillPath)
	if err != nil {
		t.Fatalf("ReadFile restored legacy: %v", err)
	}
	if string(got) != original {
		t.Fatalf("restored legacy content mismatch:\ngot:\n%s\nwant:\n%s", string(got), original)
	}
}

func TestApplier_RejectsPathTraversalAndSymlinkEscape(t *testing.T) {
	workspace := t.TempDir()
	outside := t.TempDir()
	applier := evolution.NewApplier(evolution.NewPaths(workspace, ""), nil)

	for _, badID := range []string{"../escape", "a/b", `a\b`, "..", "."} {
		if evolution.IsSafeBackupID(badID) {
			t.Errorf("IsSafeBackupID(%q) = true, want false", badID)
		}
		if _, err := applier.PreviewRollback(workspace, "demo", badID); err == nil {
			t.Errorf("expected PreviewRollback to reject backupID %q", badID)
		}
	}

	skillsDir := filepath.Join(workspace, "skills")
	if err := os.MkdirAll(skillsDir, 0o700); err != nil {
		t.Fatalf("MkdirAll skillsDir: %v", err)
	}
	linkPath := filepath.Join(skillsDir, "sym-skill")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	draft := evolution.SkillDraft{
		ID:              "draft-sym",
		WorkspaceID:     workspace,
		TargetSkillName: "sym-skill",
		ChangeKind:      evolution.ChangeKindCreate,
		HumanSummary:    "symlink test",
		BodyOrPatch:     "---\nname: sym-skill\ndescription: test\n---\n# Sym\n",
	}
	if err := applier.ApplyDraft(context.Background(), workspace, draft); err == nil {
		t.Fatal("expected ApplyDraft to reject symlink skill directory")
	}
}

func TestRuntime_ConcurrentColdPathReturnsAlreadyRunning(t *testing.T) {
	workspace := t.TempDir()
	clusterer := &blockingPatternClusterer{
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	rt, err := evolution.NewRuntime(evolution.RuntimeOptions{
		Config: config.EvolutionConfig{
			Enabled: true,
			Mode:    "draft",
		},
		PatternClusterer: clusterer,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		_, runErr := rt.RunColdPathOnceWithReport(context.Background(), workspace)
		done <- runErr
	}()

	select {
	case <-clusterer.started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first cold path run to enter clusterer")
	}

	if _, err := rt.RunColdPathOnceWithReport(
		context.Background(),
		workspace,
	); !errors.Is(err, evolution.ErrColdPathAlreadyRunning) {
		close(clusterer.release)
		t.Fatalf("expected ErrColdPathAlreadyRunning, got %v", err)
	}

	close(clusterer.release)
	if err := <-done; err != nil {
		t.Fatalf("first cold path run failed: %v", err)
	}
}
