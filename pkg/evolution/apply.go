package evolution

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/sipeed/picoclaw/pkg/fileutil"
	"github.com/sipeed/picoclaw/pkg/resourcelock"
	"github.com/sipeed/picoclaw/pkg/skills"
)

var backupIDSeq atomic.Uint64

type Applier struct {
	paths Paths
	now   func() time.Time
}

func NewApplier(paths Paths, now func() time.Time) *Applier {
	if now == nil {
		now = time.Now
	}
	return &Applier{
		paths: paths,
		now:   now,
	}
}

func (a *Applier) ApplyDraft(ctx context.Context, workspace string, draft SkillDraft) error {
	// applyDraftWithRollback returns a rollback closure for callers that need to
	// undo the write later (runtime_drafts). A successful ApplyDraft keeps the
	// applied skill, so the closure is intentionally not invoked here.
	if _, _, err := a.applyDraftWithRollback(ctx, workspace, draft); err != nil {
		return err
	}
	return nil
}

func (a *Applier) lockSkillPath(
	ctx context.Context,
	workspace, skillPath string,
	mode resourcelock.Mode,
) (func(), error) {
	rootDir := strings.TrimSpace(a.paths.RootDir)
	if rootDir == "" {
		rootDir = NewPaths(workspace, "").RootDir
	}
	return lockStoreFileInDirWithContext(ctx, filepath.Join(rootDir, ".locks"), skillPath, mode)
}

func (a *Applier) applyDraftWithRollback(
	ctx context.Context,
	workspace string,
	draft SkillDraft,
) (string, func() error, error) {
	select {
	case <-ctx.Done():
		return "", nil, ctx.Err()
	default:
	}
	if validateErr := skills.ValidateSkillName(draft.TargetSkillName); validateErr != nil {
		return "", nil, validateErr
	}

	skillsRoot := filepath.Join(workspace, "skills")
	skillDir := filepath.Join(skillsRoot, draft.TargetSkillName)
	skillPath := filepath.Join(skillDir, "SKILL.md")

	unlock, err := a.lockSkillPath(ctx, workspace, skillPath, resourcelock.Exclusive)
	if err != nil {
		return "", nil, err
	}
	defer unlock()

	if pathErr := ensurePathWithinRootNoSymlink(workspace, skillPath); pathErr != nil {
		return "", nil, pathErr
	}

	var (
		existingBytes []byte
		hadOriginal   bool
	)
	raw, err := os.ReadFile(skillPath)
	if err == nil {
		existingBytes = raw
		hadOriginal = true
	} else if !os.IsNotExist(err) {
		return "", nil, err
	}

	renderedBody, err := renderAppliedBody(draft, string(existingBytes), hadOriginal)
	if err != nil {
		return "", nil, err
	}

	if err := validateAppliedSkillBody(
		renderedBody,
		draft.TargetSkillName,
		allowsExistingFrontmatterFields(draft.ChangeKind, hadOriginal),
	); err != nil {
		return "", nil, err
	}

	renderedBytes := []byte(renderedBody)
	now := a.now().UTC()
	meta := SkillBackupMeta{
		BackupID:    generateBackupID(now),
		Workspace:   workspace,
		SkillName:   draft.TargetSkillName,
		DraftID:     strings.TrimSpace(draft.ID),
		ChangeKind:  draft.ChangeKind,
		HadOriginal: hadOriginal,
		CreatedAt:   now,
		Source:      "apply",
	}
	if hadOriginal {
		meta.PreSHA256 = sha256Hex(existingBytes)
	}
	backupDir, backupSkillPath, err := a.writeBackupSnapshot(workspace, meta, existingBytes)
	if err != nil {
		return "", nil, err
	}

	if mkdirErr := os.MkdirAll(skillDir, 0o700); mkdirErr != nil {
		return "", nil, mkdirErr
	}
	if pathErr := ensurePathWithinRootNoSymlink(workspace, skillPath); pathErr != nil {
		return "", nil, pathErr
	}
	if err := fileutil.WriteFileAtomic(skillPath, renderedBytes, 0o600); err != nil {
		return "", nil, err
	}

	meta.PostSHA256 = sha256Hex(renderedBytes)
	if err := writeBackupMeta(backupDir, meta); err != nil {
		return meta.BackupID, func() error {
			return a.rollbackSkill(skillPath, backupSkillPath, hadOriginal)
		}, err
	}

	return meta.BackupID, func() error {
		return a.rollbackSkill(skillPath, backupSkillPath, hadOriginal)
	}, nil
}

func (a *Applier) writeBackupSnapshot(
	workspace string,
	meta SkillBackupMeta,
	existingBytes []byte,
) (backupDir, backupSkillPath string, err error) {
	backupDir = filepath.Join(
		a.paths.BackupsDir,
		workspaceScopeDir(workspace),
		meta.SkillName,
		meta.BackupID,
	)
	if pathErr := ensurePathWithinRootNoSymlink(a.paths.BackupsDir, backupDir); pathErr != nil {
		return "", "", pathErr
	}
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return "", "", err
	}
	if meta.HadOriginal {
		backupSkillPath = filepath.Join(backupDir, "SKILL.md")
		if err := fileutil.WriteFileAtomic(backupSkillPath, existingBytes, 0o600); err != nil {
			return "", "", err
		}
	}
	if err := writeBackupMeta(backupDir, meta); err != nil {
		return "", "", err
	}
	return backupDir, backupSkillPath, nil
}

func writeBackupMeta(backupDir string, meta SkillBackupMeta) error {
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.WriteFileAtomic(filepath.Join(backupDir, "meta.json"), data, 0o600)
}

func generateBackupID(now time.Time) string {
	seq := backupIDSeq.Add(1)
	return fmt.Sprintf("%s-%04d", now.UTC().Format("20060102-150405.000000000"), seq%10000)
}

func (a *Applier) rollbackSkill(skillPath, backupPath string, hadOriginal bool) error {
	if hadOriginal {
		data, err := os.ReadFile(backupPath)
		if err != nil {
			return err
		}
		return fileutil.WriteFileAtomic(skillPath, data, 0o600)
	}
	if err := os.Remove(skillPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	skillDir := filepath.Dir(skillPath)
	if err := os.Remove(skillDir); err != nil && !os.IsNotExist(err) && !isDirNotEmptyError(err) {
		return err
	}
	return nil
}

func isDirNotEmptyError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "directory not empty")
}

func validateAppliedSkillBody(body, targetSkillName string, allowExtraFrontmatterFields bool) error {
	body = strings.TrimSpace(body)
	if !strings.HasPrefix(body, "---\n") {
		return fmt.Errorf("skill frontmatter is required")
	}
	if !strings.Contains(body, "\n# ") {
		return fmt.Errorf("skill heading is required")
	}
	frontmatter, _ := splitSkillFrontmatter(body)
	fields, err := parseSkillFrontmatterFields(frontmatter, allowExtraFrontmatterFields)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(fields["name"])
	if name == "" {
		return fmt.Errorf("skill frontmatter name is required")
	}
	if name != targetSkillName {
		return fmt.Errorf("skill frontmatter name %q does not match target skill %q", name, targetSkillName)
	}
	if strings.TrimSpace(fields["description"]) == "" {
		return fmt.Errorf("skill frontmatter description is required")
	}
	return nil
}

func allowsExistingFrontmatterFields(kind ChangeKind, hadOriginal bool) bool {
	return hadOriginal && (kind == ChangeKindAppend || kind == ChangeKindMerge)
}

func renderAppliedBody(draft SkillDraft, existingBody string, hadOriginal bool) (string, error) {
	switch draft.ChangeKind {
	case ChangeKindCreate:
		if hadOriginal {
			return "", fmt.Errorf("cannot create skill %q: skill already exists", draft.TargetSkillName)
		}
		return renderDeployableSkillBody(draft.BodyOrPatch), nil
	case ChangeKindReplace:
		if !hadOriginal {
			return "", fmt.Errorf("cannot replace skill %q: skill does not exist", draft.TargetSkillName)
		}
		return renderDeployableSkillBody(draft.BodyOrPatch), nil
	case ChangeKindAppend:
		patch, err := renderDeployablePatchBody(draft.BodyOrPatch, draft.TargetSkillName)
		if err != nil {
			return "", err
		}
		if !hadOriginal || strings.TrimSpace(existingBody) == "" {
			return renderDeployableSkillBody(draft.BodyOrPatch), nil
		}
		return strings.TrimRight(existingBody, "\n") + "\n\n" + strings.TrimLeft(patch, "\n"), nil
	case ChangeKindMerge:
		patch, err := renderDeployablePatchBody(draft.BodyOrPatch, draft.TargetSkillName)
		if err != nil {
			return "", err
		}
		if !hadOriginal || strings.TrimSpace(existingBody) == "" {
			return renderDeployableSkillBody(draft.BodyOrPatch), nil
		}
		mergedSection := strings.Join([]string{
			"",
			"## Merged Knowledge",
			strings.TrimSpace(patch),
			"",
		}, "\n")
		return strings.TrimRight(existingBody, "\n") + mergedSection, nil
	default:
		return "", fmt.Errorf("unsupported change_kind %q", draft.ChangeKind)
	}
}

func renderDeployablePatchBody(body, targetSkillName string) (string, error) {
	body = renderDeployableSkillBody(body)
	frontmatter, markdownBody := splitSkillFrontmatter(body)
	if frontmatter == "" {
		markdownBody = body
	} else {
		fields, err := parseSkillFrontmatterFields(frontmatter, true)
		if err != nil {
			return "", err
		}
		if name := strings.TrimSpace(fields["name"]); name != "" && name != targetSkillName {
			return "", fmt.Errorf(
				"skill patch frontmatter name %q does not match target skill %q",
				name,
				targetSkillName,
			)
		}
	}
	return strings.TrimSpace(stripLeadingH1(markdownBody)), nil
}

func splitSkillFrontmatter(body string) (frontmatter, markdownBody string) {
	normalized := strings.ReplaceAll(strings.TrimSpace(body), "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return "", body
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		return "", body
	}
	return strings.Join(lines[1:end], "\n"), strings.TrimLeft(strings.Join(lines[end+1:], "\n"), "\n")
}

func parseSkillFrontmatterFields(frontmatter string, allowExtraFields bool) (map[string]string, error) {
	var raw map[string]any
	if err := yaml.Unmarshal([]byte(frontmatter), &raw); err != nil {
		return nil, fmt.Errorf("invalid skill frontmatter: %w", err)
	}
	for key := range raw {
		if key != "name" && key != "description" {
			if allowExtraFields {
				continue
			}
			return nil, fmt.Errorf("unsupported skill frontmatter field %q", key)
		}
	}

	var typed struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal([]byte(frontmatter), &typed); err != nil {
		return nil, fmt.Errorf("invalid skill frontmatter: %w", err)
	}
	return map[string]string{
		"name":        typed.Name,
		"description": typed.Description,
	}, nil
}

func stripLeadingH1(body string) string {
	lines := strings.Split(strings.TrimLeft(body, "\n"), "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	if len(lines) > 0 && strings.HasPrefix(strings.TrimSpace(lines[0]), "# ") {
		lines = lines[1:]
	}
	return strings.Join(lines, "\n")
}

func errorsJoin(errs ...error) error {
	var first error
	for _, err := range errs {
		if err == nil {
			continue
		}
		if first == nil {
			first = err
			continue
		}
		first = fmt.Errorf("%w; %v", first, err)
	}
	return first
}
