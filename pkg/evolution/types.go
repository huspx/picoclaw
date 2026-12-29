package evolution

import (
	"strings"
	"time"
)

type RecordKind string

const (
	RecordKindTask       RecordKind = "task"
	RecordKindPattern    RecordKind = "pattern"
	legacyRecordKindCase RecordKind = "case"
	legacyRecordKindRule RecordKind = "rule"
	// Deprecated: use RecordKindTask.
	RecordKindCase = RecordKindTask
	// Deprecated: use RecordKindPattern.
	RecordKindRule = RecordKindPattern
)

type RecordStatus string

type DraftType string

const (
	DraftTypeWorkflow DraftType = "workflow"
	DraftTypeShortcut DraftType = "shortcut"
)

type ChangeKind string

const (
	ChangeKindCreate  ChangeKind = "create"
	ChangeKindAppend  ChangeKind = "append"
	ChangeKindReplace ChangeKind = "replace"
	ChangeKindMerge   ChangeKind = "merge"
)

type DraftStatus string

const (
	DraftStatusCandidate   DraftStatus = "candidate"
	DraftStatusQuarantined DraftStatus = "quarantined"
	DraftStatusAccepted    DraftStatus = "accepted"
)

type SkillStatus string

const (
	SkillStatusActive   SkillStatus = "active"
	SkillStatusCold     SkillStatus = "cold"
	SkillStatusArchived SkillStatus = "archived"
	SkillStatusDeleted  SkillStatus = "deleted"
)

type AttemptTrail struct {
	AttemptedSkills       []string               `json:"attempted_skills,omitempty"`
	FinalSuccessfulPath   []string               `json:"final_successful_path,omitempty"`
	SkillContextSnapshots []SkillContextSnapshot `json:"skill_context_snapshots,omitempty"`
}

type SkillContextSnapshot struct {
	Sequence   int      `json:"sequence"`
	Trigger    string   `json:"trigger"`
	SkillNames []string `json:"skill_names,omitempty"`
}

type ToolExecutionRecord struct {
	Name         string   `json:"name"`
	Success      bool     `json:"success"`
	ErrorSummary string   `json:"error_summary,omitempty"`
	SkillNames   []string `json:"skill_names,omitempty"`
}

type LearningRecord struct {
	ID                   string                `json:"id"`
	Kind                 RecordKind            `json:"kind"`
	WorkspaceID          string                `json:"workspace_id"`
	CreatedAt            time.Time             `json:"created_at"`
	UpdatedAt            *time.Time            `json:"updated_at,omitempty"`
	SessionKey           string                `json:"session_key,omitempty"`
	TaskHash             string                `json:"task_hash,omitempty"`
	Summary              string                `json:"summary"`
	UserGoal             string                `json:"user_goal,omitempty"`
	FinalOutput          string                `json:"final_output,omitempty"`
	Source               map[string]any        `json:"source,omitempty"`
	Status               RecordStatus          `json:"status"`
	Success              *bool                 `json:"success,omitempty"`
	SuccessJudged        bool                  `json:"success_judged,omitempty"`
	SuccessJudgeReason   string                `json:"success_judge_reason,omitempty"`
	ToolKinds            []string              `json:"tool_kinds,omitempty"`
	ToolExecutions       []ToolExecutionRecord `json:"tool_executions,omitempty"`
	InitialSkillNames    []string              `json:"initial_skill_names,omitempty"`
	AddedSkillNames      []string              `json:"added_skill_names,omitempty"`
	UsedSkillNames       []string              `json:"used_skill_names,omitempty"`
	AllLoadedSkillNames  []string              `json:"all_loaded_skill_names,omitempty"`
	ActiveSkillNames     []string              `json:"active_skill_names,omitempty"`
	AttemptTrail         *AttemptTrail         `json:"attempt_trail,omitempty"`
	Signals              []string              `json:"signals,omitempty"`
	SourceRecordIDs      []string              `json:"source_record_ids,omitempty"`
	TaskRecordIDs        []string              `json:"task_record_ids,omitempty"`
	Label                string                `json:"label,omitempty"`
	ClusterReason        string                `json:"cluster_reason,omitempty"`
	EventCount           int                   `json:"event_count,omitempty"`
	SuccessRate          float64               `json:"success_rate,omitempty"`
	MaturityScore        float64               `json:"maturity_score,omitempty"`
	WinningPath          []string              `json:"winning_path,omitempty"`
	LateAddedSkills      []string              `json:"late_added_skills,omitempty"`
	FinalSnapshotTrigger string                `json:"final_snapshot_trigger,omitempty"`
	MatchedSkillNames    []string              `json:"matched_skill_names,omitempty"`
	AgentID              string                `json:"agent_id,omitempty"`
	Audience             string                `json:"audience,omitempty"`
	Private              bool                  `json:"private,omitempty"`
	SourceProvider       string                `json:"source_provider,omitempty"`
	SourceModel          string                `json:"source_model,omitempty"`
}

// ExternallyEvaluable reports whether a record carries explicit non-private
// source markers. Private, unknown and unmarked records stay local.
func (r LearningRecord) ExternallyEvaluable() bool {
	if r.Private {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(r.Audience)) {
	case "shared", "local":
		return strings.TrimSpace(r.AgentID) != ""
	default:
		return false
	}
}

type SkillDraft struct {
	ID                 string      `json:"id"`
	WorkspaceID        string      `json:"workspace_id"`
	CreatedAt          time.Time   `json:"created_at"`
	UpdatedAt          *time.Time  `json:"updated_at,omitempty"`
	SourceRecordID     string      `json:"source_record_id"`
	TargetSkillName    string      `json:"target_skill_name"`
	MatchedSkillRefs   []string    `json:"matched_skill_refs,omitempty"`
	DraftType          DraftType   `json:"draft_type"`
	ChangeKind         ChangeKind  `json:"change_kind"`
	HumanSummary       string      `json:"human_summary"`
	IntendedUseCases   []string    `json:"intended_use_cases,omitempty"`
	PreferredEntryPath []string    `json:"preferred_entry_path,omitempty"`
	AvoidPatterns      []string    `json:"avoid_patterns,omitempty"`
	BodyOrPatch        string      `json:"body_or_patch"`
	Status             DraftStatus `json:"status"`
	ReviewNotes        []string    `json:"review_notes,omitempty"`
	ScanFindings       []string    `json:"scan_findings,omitempty"`
}

type SkillVersionEntry struct {
	Version        string    `json:"version"`
	Action         string    `json:"action"`
	Timestamp      time.Time `json:"timestamp"`
	DraftID        string    `json:"draft_id,omitempty"`
	BackupID       string    `json:"backup_id,omitempty"`
	Summary        string    `json:"summary"`
	Rollback       bool      `json:"rollback,omitempty"`
	RollbackReason string    `json:"rollback_reason,omitempty"`
}

// SkillBackupMeta describes one backup snapshot created before applying or
// rolling back a skill change.
type SkillBackupMeta struct {
	BackupID    string     `json:"backup_id"`
	Workspace   string     `json:"workspace"`
	SkillName   string     `json:"skill_name"`
	DraftID     string     `json:"draft_id,omitempty"`
	ChangeKind  ChangeKind `json:"change_kind,omitempty"`
	HadOriginal bool       `json:"had_original"`
	CreatedAt   time.Time  `json:"created_at"`
	PreSHA256   string     `json:"pre_sha256,omitempty"`
	PostSHA256  string     `json:"post_sha256,omitempty"`
	Source      string     `json:"source,omitempty"`
}

// RollbackPreview summarizes the effect and drift status of rolling back a skill
// to a chosen backup snapshot.
type RollbackPreview struct {
	Workspace     string          `json:"workspace"`
	SkillName     string          `json:"skill_name"`
	Backup        SkillBackupMeta `json:"backup"`
	Action        string          `json:"action"`
	CurrentSHA256 string          `json:"current_sha256,omitempty"`
	TargetSHA256  string          `json:"target_sha256,omitempty"`
	Drifted       bool            `json:"drifted"`
	DiffPreview   string          `json:"diff_preview"`
}

// RollbackResult describes the completed outcome of a skill rollback.
type RollbackResult struct {
	Workspace           string          `json:"workspace"`
	SkillName           string          `json:"skill_name"`
	RestoredFromBackup  string          `json:"restored_from_backup"`
	PreRollbackBackupID string          `json:"pre_rollback_backup_id,omitempty"`
	Action              string          `json:"action"`
	Drifted             bool            `json:"drifted"`
	Forced              bool            `json:"forced"`
	RestoredAt          time.Time       `json:"restored_at"`
	Backup              SkillBackupMeta `json:"backup"`
}

// ColdPathReport summarizes one cold-path evolution run.
type ColdPathReport struct {
	RunID             string    `json:"run_id"`
	Workspace         string    `json:"workspace"`
	Mode              string    `json:"mode"`
	StartedAt         time.Time `json:"started_at"`
	FinishedAt        time.Time `json:"finished_at"`
	RecordsConsidered int       `json:"records_considered"`
	ClustersUpdated   int       `json:"clusters_updated"`
	DraftsCreated     int       `json:"drafts_created"`
	DraftsApplied     int       `json:"drafts_applied"`
	DraftsQuarantined int       `json:"drafts_quarantined"`
	SkippedReason     string    `json:"skipped_reason,omitempty"`
}

// Status reports current evolution configuration and persisted artifact counts.
type Status struct {
	Enabled             bool     `json:"enabled"`
	Mode                string   `json:"mode"`
	StateDir            string   `json:"state_dir,omitempty"`
	ColdPathTrigger     string   `json:"cold_path_trigger,omitempty"`
	ColdPathTimes       []string `json:"cold_path_times,omitempty"`
	LLMEnabled          bool     `json:"llm_enabled"`
	LLMAllowedReceivers []string `json:"llm_allowed_receivers,omitempty"`
	Workspace           string   `json:"workspace"`
	Workspaces          []string `json:"workspaces,omitempty"`
	TaskCount           int      `json:"task_count"`
	PatternCount        int      `json:"pattern_count"`
	DraftCount          int      `json:"draft_count"`
	BackupCount         int      `json:"backup_count"`
	Running             bool     `json:"running"`
}

type SkillProfile struct {
	SkillName          string              `json:"skill_name"`
	WorkspaceID        string              `json:"workspace_id"`
	CurrentVersion     string              `json:"current_version"`
	Status             SkillStatus         `json:"status"`
	Origin             string              `json:"origin"`
	HumanSummary       string              `json:"human_summary"`
	ChangeReason       string              `json:"change_reason,omitempty"`
	IntendedUseCases   []string            `json:"intended_use_cases,omitempty"`
	PreferredEntryPath []string            `json:"preferred_entry_path,omitempty"`
	AvoidPatterns      []string            `json:"avoid_patterns,omitempty"`
	LastUsedAt         time.Time           `json:"last_used_at"`
	UseCount           int                 `json:"use_count"`
	RetentionScore     float64             `json:"retention_score"`
	VersionHistory     []SkillVersionEntry `json:"version_history"`
}
