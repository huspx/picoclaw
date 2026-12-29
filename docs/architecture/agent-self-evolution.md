# Agent Self-Evolution

Agent self-evolution lets PicoClaw learn from completed turns and turn repeated successful behavior into skill improvements. The runtime is controlled by the top-level `evolution` config block.

## Flow

The hot path runs at the end of an agent turn. When `evolution.enabled` is true, it records a learning record with the turn summary, success state, used skills, tool executions, and session/workspace metadata. Heartbeat turns are skipped.

The cold path groups related task records, checks the configured success threshold, and prepares skill drafts for patterns that have enough evidence. Drafts can target new skills or append/replace/merge existing workspace skills.

The apply path validates generated `SKILL.md` content before writing. Invalid drafts are rejected before a skill directory or file is created.

## Safety Considerations

Evolution creates a persistent feedback loop: user input can become a task record, task records can be clustered into an LLM-generated draft, and an accepted draft can become `SKILL.md` content that is loaded into future agent prompts. Treat generated skill content as prompt-sensitive material, especially in `apply` mode.

The current local scanner is a narrow guardrail, not a complete safety boundary. It rejects structurally invalid drafts and a small set of obvious secret-like substrings, but it does not reliably detect prompt injection, unsafe instructions, or every form of sensitive data. Use `observe` or `draft` when human review is required before skill changes reach disk.

In `apply` mode, accepted drafts can update workspace skills automatically. Existing skills are backed up before replacement, and operators can inspect backups, preview diffs (with drift detection), and run a safe rollback that creates a `pre-rollback` backup before restoring `SKILL.md`.

## Modes

| Mode | Behavior |
|------|----------|
| `observe` | Record learning data only. No cold-path draft generation runs automatically. |
| `draft` | Record learning data and generate candidate skill drafts when the cold path runs. |
| `apply` | Generate drafts and allow accepted drafts to update workspace skills. |

When `evolution.enabled` is false, `mode` is treated as disabled at runtime.

## Cold Path Trigger

`cold_path_trigger` only matters in `draft` and `apply` modes.

| Trigger | Behavior |
|---------|----------|
| `after_turn` | Run the cold path after eligible turns. |
| `scheduled` | Run the cold path at configured `cold_path_times`. |
| `manual` | Do not run automatically. Trigger a single cycle on demand via CLI (`picoclaw evolution run`), HTTP API (`POST /api/evolution/run`), or the dashboard. |

`cold_path_times` uses `HH:MM` strings and is ignored unless the trigger is `scheduled`.

## Manual Cold-Path Runs & Safe Rollback

Operators can inspect status, trigger one cold-path cycle, list backups, preview rollback diffs, and roll back skill updates from the CLI, Launcher API, or dashboard:

- **CLI** (`picoclaw evolution`):
  - `picoclaw evolution status [--workspace <dir>] [--json]` — show configuration, record/pattern/draft/backup counts, and gateway state.
  - `picoclaw evolution run [--workspace <dir>] [--json]` — trigger one cold-path cycle (routes through the running gateway's `/api/internal/evolution/run` when available, otherwise runs offline locally) and report `records_considered`, `clusters_updated`, `drafts_created`, `drafts_applied`, and `drafts_quarantined`.
  - `picoclaw evolution backups [skill] [--workspace <dir>] [--json]` — list available skill backups.
  - `picoclaw evolution rollback <skill> [--backup-id <id>] [--yes] [--force] [--workspace <dir>] [--json]` — prints a diff preview by default; `--yes` applies the rollback after creating a `pre-rollback` backup. If the live `SKILL.md` was modified after backup (`ErrRollbackDrifted`), `--force` is required to overwrite it.
- **Launcher API**:
  - `GET /api/evolution/status`
  - `POST /api/evolution/run`
  - `GET /api/evolution/backups`
  - `POST /api/evolution/rollback/preview`
  - `POST /api/evolution/rollback`

## State

By default, evolution state is stored under the workspace. `state_dir` can redirect that state to another directory. The state includes learning records, clustered pattern records, drafts, and skill profiles.

For user-facing configuration fields, see the [Configuration Guide](../guides/configuration.md#agent-self-evolution).
