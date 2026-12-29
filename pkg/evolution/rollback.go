package evolution

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/fileutil"
	"github.com/sipeed/picoclaw/pkg/resourcelock"
	"github.com/sipeed/picoclaw/pkg/skills"
)

// ErrRollbackDrifted is returned when the live SKILL.md no longer matches the
// post-apply hash recorded in backup metadata and force is false.
var ErrRollbackDrifted = errors.New("evolution: skill modified since backup")

// ErrBackupNotFound is returned when no matching backup snapshot exists.
var ErrBackupNotFound = errors.New("evolution: backup not found")

const (
	RollbackActionRestore       = "restore"
	RollbackActionDeleteCreated = "delete_created"
)

var safeBackupIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// IsSafeBackupID verifies that backupID contains only safe filename characters
// and cannot traverse parent directories.
func IsSafeBackupID(backupID string) bool {
	if backupID == "" || backupID == "." || backupID == ".." {
		return false
	}
	if strings.Contains(backupID, "/") || strings.Contains(backupID, `\`) || strings.Contains(backupID, "..") {
		return false
	}
	return safeBackupIDPattern.MatchString(backupID)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func ensurePathWithinRootNoSymlink(root, target string) error {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	absRoot = filepath.Clean(absRoot)
	absTarget = filepath.Clean(absTarget)

	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil {
		return err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("evolution: path %q escapes root %q", target, root)
	}
	if rel == "." {
		return nil
	}

	// Reject symlinks on every existing segment below root.
	current := absRoot
	for _, segment := range strings.Split(rel, string(filepath.Separator)) {
		if segment == "" || segment == "." {
			continue
		}
		current = filepath.Join(current, segment)
		info, statErr := os.Lstat(current)
		if errors.Is(statErr, os.ErrNotExist) {
			break
		}
		if statErr != nil {
			return statErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("evolution: symlink not allowed at %q", current)
		}
	}

	// Also verify resolved real paths for the longest existing ancestor.
	realRoot, rootErr := resolveLongestExisting(absRoot)
	if rootErr != nil {
		return rootErr
	}
	realTarget, targetErr := resolveLongestExisting(absTarget)
	if targetErr != nil {
		return targetErr
	}
	realRel, err := filepath.Rel(realRoot, realTarget)
	if err != nil {
		return err
	}
	if realRel == ".." || strings.HasPrefix(realRel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("evolution: resolved path %q escapes root %q", realTarget, realRoot)
	}
	return nil
}

func resolveLongestExisting(path string) (string, error) {
	current := filepath.Clean(path)
	var tail []string
	for {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return filepath.Clean(resolved), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return filepath.Clean(path), nil
		}
		tail = append(tail, filepath.Base(current))
		current = parent
	}
}

// ListBackups lists backups for workspace using the default state directory.
func ListBackups(workspace, skillName string) ([]SkillBackupMeta, error) {
	return NewApplier(NewPaths(workspace, ""), nil).ListBackups(workspace, skillName)
}

// PreviewRollback previews rolling back a skill using the default state directory.
func PreviewRollback(workspace, skillName, backupID string) (RollbackPreview, error) {
	return NewApplier(NewPaths(workspace, ""), nil).PreviewRollback(workspace, skillName, backupID)
}

// RollbackSkill rolls back a skill using the default state directory.
func RollbackSkill(
	ctx context.Context,
	workspace, skillName, backupID string,
	force bool,
) (RollbackResult, error) {
	return NewApplier(NewPaths(workspace, ""), nil).RollbackSkill(ctx, workspace, skillName, backupID, force)
}

// ListBackups returns backup metadata for one skill (or all skills when
// skillName is empty), sorted newest first. Legacy backup directories without
// meta.json that contain SKILL.md are included as read-compatible entries.
func (a *Applier) ListBackups(workspace, skillName string) ([]SkillBackupMeta, error) {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return nil, fmt.Errorf("workspace is required")
	}
	skillName = strings.TrimSpace(skillName)
	if skillName != "" {
		if err := skills.ValidateSkillName(skillName); err != nil {
			return nil, err
		}
	}

	wsBackupRoot := filepath.Join(a.paths.BackupsDir, workspaceScopeDir(workspace))
	if err := ensurePathWithinRootNoSymlink(a.paths.BackupsDir, wsBackupRoot); err != nil {
		return nil, err
	}

	var skillNames []string
	if skillName != "" {
		skillNames = []string{skillName}
	} else {
		entries, err := os.ReadDir(wsBackupRoot)
		if errors.Is(err, os.ErrNotExist) {
			return []SkillBackupMeta{}, nil
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			if skills.ValidateSkillName(entry.Name()) != nil {
				continue
			}
			skillNames = append(skillNames, entry.Name())
		}
	}

	out := make([]SkillBackupMeta, 0)
	for _, name := range skillNames {
		skillBackupDir := filepath.Join(wsBackupRoot, name)
		if err := ensurePathWithinRootNoSymlink(a.paths.BackupsDir, skillBackupDir); err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(skillBackupDir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			id := entry.Name()
			if !IsSafeBackupID(id) {
				continue
			}
			meta, ok, loadErr := a.loadBackupMeta(workspace, name, id)
			if loadErr != nil {
				return nil, loadErr
			}
			if ok {
				out = append(out, meta)
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		if out[i].BackupID != out[j].BackupID {
			return out[i].BackupID > out[j].BackupID
		}
		return out[i].SkillName < out[j].SkillName
	})
	return out, nil
}

func (a *Applier) loadBackupMeta(workspace, skillName, backupID string) (SkillBackupMeta, bool, error) {
	backupDir := filepath.Join(a.paths.BackupsDir, workspaceScopeDir(workspace), skillName, backupID)
	if err := ensurePathWithinRootNoSymlink(a.paths.BackupsDir, backupDir); err != nil {
		return SkillBackupMeta{}, false, err
	}
	info, err := os.Lstat(backupDir)
	if errors.Is(err, os.ErrNotExist) {
		return SkillBackupMeta{}, false, nil
	}
	if err != nil {
		return SkillBackupMeta{}, false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return SkillBackupMeta{}, false, fmt.Errorf("evolution: invalid backup directory %q", backupDir)
	}

	metaPath := filepath.Join(backupDir, "meta.json")
	if err := ensurePathWithinRootNoSymlink(a.paths.BackupsDir, metaPath); err != nil {
		return SkillBackupMeta{}, false, err
	}
	metaData, err := os.ReadFile(metaPath)
	if err == nil {
		var meta SkillBackupMeta
		if unmarshalErr := json.Unmarshal(metaData, &meta); unmarshalErr != nil {
			return SkillBackupMeta{}, false, fmt.Errorf("evolution: decode backup meta %q: %w", metaPath, unmarshalErr)
		}
		if meta.BackupID == "" {
			meta.BackupID = backupID
		}
		if meta.Workspace == "" {
			meta.Workspace = workspace
		}
		if meta.SkillName == "" {
			meta.SkillName = skillName
		}
		return meta, true, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return SkillBackupMeta{}, false, err
	}

	// Backward compatibility: legacy backups only stored SKILL.md without meta.json.
	skillBackupPath := filepath.Join(backupDir, "SKILL.md")
	if err := ensurePathWithinRootNoSymlink(a.paths.BackupsDir, skillBackupPath); err != nil {
		return SkillBackupMeta{}, false, err
	}
	raw, err := os.ReadFile(skillBackupPath)
	if errors.Is(err, os.ErrNotExist) {
		return SkillBackupMeta{}, false, nil
	}
	if err != nil {
		return SkillBackupMeta{}, false, err
	}
	createdAt := parseLegacyBackupTimestamp(backupID, info.ModTime().UTC())
	return SkillBackupMeta{
		BackupID:    backupID,
		Workspace:   workspace,
		SkillName:   skillName,
		HadOriginal: true,
		CreatedAt:   createdAt,
		PreSHA256:   sha256Hex(raw),
		Source:      "legacy",
	}, true, nil
}

func parseLegacyBackupTimestamp(backupID string, fallback time.Time) time.Time {
	for _, layout := range []string{"20060102-150405.000000000", "20060102-150405"} {
		if parsed, err := time.Parse(layout, backupID); err == nil {
			return parsed.UTC()
		}
		if len(backupID) > len(layout) {
			if parsed, err := time.Parse(layout, backupID[:len(layout)]); err == nil {
				return parsed.UTC()
			}
		}
	}
	return fallback
}

func (a *Applier) resolveBackupMeta(workspace, skillName, backupID string) (SkillBackupMeta, string, error) {
	if err := skills.ValidateSkillName(skillName); err != nil {
		return SkillBackupMeta{}, "", err
	}
	backupID = strings.TrimSpace(backupID)
	if backupID == "" {
		backups, err := a.ListBackups(workspace, skillName)
		if err != nil {
			return SkillBackupMeta{}, "", err
		}
		if len(backups) == 0 {
			return SkillBackupMeta{}, "", fmt.Errorf("%w: skill %q", ErrBackupNotFound, skillName)
		}
		backupID = backups[0].BackupID
	}
	if !IsSafeBackupID(backupID) {
		return SkillBackupMeta{}, "", fmt.Errorf("evolution: invalid backup id %q", backupID)
	}
	meta, ok, err := a.loadBackupMeta(workspace, skillName, backupID)
	if err != nil {
		return SkillBackupMeta{}, "", err
	}
	if !ok {
		return SkillBackupMeta{}, "", fmt.Errorf("%w: skill %q backup %q", ErrBackupNotFound, skillName, backupID)
	}
	backupDir := filepath.Join(a.paths.BackupsDir, workspaceScopeDir(workspace), skillName, backupID)
	return meta, backupDir, nil
}

// PreviewRollback builds a line diff and drift report for rolling back a skill.
// When backupID is empty, the newest backup for skillName is selected.
func (a *Applier) PreviewRollback(workspace, skillName, backupID string) (RollbackPreview, error) {
	preview, _, _, err := a.buildRollbackPreviewInternal(workspace, skillName, backupID)
	return preview, err
}

func (a *Applier) buildRollbackPreviewInternal(
	workspace, skillName, backupID string,
) (RollbackPreview, []byte, []byte, error) {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return RollbackPreview{}, nil, nil, fmt.Errorf("workspace is required")
	}
	meta, backupDir, err := a.resolveBackupMeta(workspace, skillName, backupID)
	if err != nil {
		return RollbackPreview{}, nil, nil, err
	}

	skillPath := filepath.Join(workspace, "skills", skillName, "SKILL.md")
	if pathErr := ensurePathWithinRootNoSymlink(workspace, skillPath); pathErr != nil {
		return RollbackPreview{}, nil, nil, pathErr
	}
	var (
		currentBytes []byte
		currentSHA   string
	)
	rawCurrent, err := os.ReadFile(skillPath)
	if err == nil {
		currentBytes = rawCurrent
		currentSHA = sha256Hex(rawCurrent)
	} else if !errors.Is(err, os.ErrNotExist) {
		return RollbackPreview{}, nil, nil, err
	}

	var (
		targetBytes []byte
		targetSHA   string
		action      = RollbackActionDeleteCreated
	)
	if meta.HadOriginal {
		action = RollbackActionRestore
		backupSkillPath := filepath.Join(backupDir, "SKILL.md")
		if pathErr := ensurePathWithinRootNoSymlink(a.paths.BackupsDir, backupSkillPath); pathErr != nil {
			return RollbackPreview{}, nil, nil, pathErr
		}
		rawTarget, readErr := os.ReadFile(backupSkillPath)
		if readErr != nil {
			return RollbackPreview{}, nil, nil, fmt.Errorf("evolution: read backup SKILL.md: %w", readErr)
		}
		targetBytes = rawTarget
		targetSHA = sha256Hex(rawTarget)
	}

	drifted := meta.PostSHA256 != "" && currentSHA != meta.PostSHA256
	preview := RollbackPreview{
		Workspace:     workspace,
		SkillName:     skillName,
		Backup:        meta,
		Action:        action,
		CurrentSHA256: currentSHA,
		TargetSHA256:  targetSHA,
		Drifted:       drifted,
		DiffPreview:   buildLineDiffPreview(string(currentBytes), string(targetBytes)),
	}
	return preview, currentBytes, targetBytes, nil
}

// RollbackSkill restores a skill to a prior backup snapshot (or removes a newly
// created skill when the backup recorded had_original=false). It saves a
// pre-rollback snapshot first and appends a rollback entry to SkillProfile.
func (a *Applier) RollbackSkill(
	ctx context.Context,
	workspace, skillName, backupID string,
	force bool,
) (RollbackResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return RollbackResult{}, err
	}
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return RollbackResult{}, fmt.Errorf("workspace is required")
	}
	if err := skills.ValidateSkillName(skillName); err != nil {
		return RollbackResult{}, err
	}

	skillPath := filepath.Join(workspace, "skills", skillName, "SKILL.md")
	unlock, err := a.lockSkillPath(ctx, workspace, skillPath, resourcelock.Exclusive)
	if err != nil {
		return RollbackResult{}, err
	}
	defer unlock()

	preview, currentBytes, targetBytes, err := a.buildRollbackPreviewInternal(workspace, skillName, backupID)
	if err != nil {
		return RollbackResult{}, err
	}
	if preview.Drifted && !force {
		return RollbackResult{}, fmt.Errorf(
			"%w: skill %q backup %q",
			ErrRollbackDrifted,
			skillName,
			preview.Backup.BackupID,
		)
	}

	now := a.now().UTC()
	hasCurrent := false
	if _, statErr := os.Lstat(skillPath); statErr == nil {
		hasCurrent = true
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return RollbackResult{}, statErr
	}
	preMeta := SkillBackupMeta{
		BackupID:    generateBackupID(now),
		Workspace:   workspace,
		SkillName:   skillName,
		DraftID:     preview.Backup.DraftID,
		HadOriginal: hasCurrent,
		CreatedAt:   now,
		Source:      "pre-rollback",
	}
	if hasCurrent {
		preMeta.PreSHA256 = sha256Hex(currentBytes)
	}
	preBackupDir, _, err := a.writeBackupSnapshot(workspace, preMeta, currentBytes)
	if err != nil {
		return RollbackResult{}, err
	}

	skillDir := filepath.Dir(skillPath)
	if preview.Backup.HadOriginal {
		if mkdirErr := os.MkdirAll(skillDir, 0o700); mkdirErr != nil {
			return RollbackResult{}, mkdirErr
		}
		if pathErr := ensurePathWithinRootNoSymlink(workspace, skillPath); pathErr != nil {
			return RollbackResult{}, pathErr
		}
		if writeErr := fileutil.WriteFileAtomic(skillPath, targetBytes, 0o600); writeErr != nil {
			return RollbackResult{}, writeErr
		}
		preMeta.PostSHA256 = sha256Hex(targetBytes)
	} else {
		if rmErr := os.Remove(skillPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return RollbackResult{}, rmErr
		}
		if rmDirErr := os.Remove(skillDir); rmDirErr != nil &&
			!errors.Is(rmDirErr, os.ErrNotExist) &&
			!isDirNotEmptyError(rmDirErr) {
			return RollbackResult{}, rmDirErr
		}
		preMeta.PostSHA256 = ""
	}
	if err := writeBackupMeta(preBackupDir, preMeta); err != nil {
		return RollbackResult{}, err
	}

	reason := fmt.Sprintf("manual rollback to backup %s", preview.Backup.BackupID)
	if preview.Drifted && force {
		reason += " (forced overwrite of modified skill)"
	}
	store := NewStore(a.paths)
	if err := store.UpdateProfile(workspace, skillName, func(profile *SkillProfile, exists bool) error {
		if !exists {
			*profile = SkillProfile{
				SkillName:   skillName,
				WorkspaceID: workspace,
				Origin:      "evolved",
			}
		}
		profile.SkillName = skillName
		profile.WorkspaceID = workspace
		profile.CurrentVersion = preview.Backup.BackupID
		if !preview.Backup.HadOriginal {
			profile.Status = SkillStatusDeleted
		} else {
			profile.Status = SkillStatusActive
		}
		profile.VersionHistory = append(profile.VersionHistory, SkillVersionEntry{
			Version:        preview.Backup.BackupID,
			Action:         "rollback",
			Timestamp:      now,
			DraftID:        preview.Backup.DraftID,
			BackupID:       preview.Backup.BackupID,
			Summary:        fmt.Sprintf("Rolled back skill %s to backup %s", skillName, preview.Backup.BackupID),
			Rollback:       true,
			RollbackReason: reason,
		})
		return nil
	}); err != nil {
		return RollbackResult{}, err
	}

	return RollbackResult{
		Workspace:           workspace,
		SkillName:           skillName,
		RestoredFromBackup:  preview.Backup.BackupID,
		PreRollbackBackupID: preMeta.BackupID,
		Action:              preview.Action,
		Drifted:             preview.Drifted,
		Forced:              force,
		RestoredAt:          now,
		Backup:              preview.Backup,
	}, nil
}
