import { requestJson } from "@/api/http"

export interface EvolutionStatus {
  enabled: boolean
  mode: string
  state_dir?: string
  cold_path_trigger?: string
  cold_path_times?: string[]
  llm_enabled: boolean
  llm_allowed_receivers?: string[]
  workspace: string
  workspaces?: string[]
  task_count: number
  pattern_count: number
  draft_count: number
  backup_count: number
  running: boolean
}

export interface EvolutionStatusResponse {
  status: EvolutionStatus
  gateway_running: boolean
}

export interface EvolutionColdPathReport {
  run_id: string
  workspace: string
  mode: string
  started_at: string
  finished_at: string
  records_considered: number
  clusters_updated: number
  drafts_created: number
  drafts_applied: number
  drafts_quarantined: number
  skipped_reason?: string
}

export interface EvolutionRunResponse {
  source: string
  report: EvolutionColdPathReport
}

export interface EvolutionBackupMeta {
  backup_id: string
  workspace: string
  skill_name: string
  draft_id?: string
  change_kind?: string
  had_original: boolean
  created_at: string
  pre_sha256?: string
  post_sha256?: string
  source?: string
}

export interface EvolutionBackupsResponse {
  workspace: string
  skill?: string
  backups: EvolutionBackupMeta[]
}

export interface EvolutionRollbackPreview {
  workspace: string
  skill_name: string
  backup: EvolutionBackupMeta
  action: "restore" | "delete_created" | string
  current_sha256?: string
  target_sha256?: string
  drifted: boolean
  diff_preview: string
}

export interface EvolutionRollbackResult {
  workspace: string
  skill_name: string
  restored_from_backup: string
  pre_rollback_backup_id?: string
  action: string
  drifted: boolean
  forced: boolean
  restored_at: string
  backup: EvolutionBackupMeta
}

export interface EvolutionRollbackRequest {
  workspace?: string
  skill_name: string
  backup_id?: string
  confirm: boolean
  force?: boolean
}

export async function getEvolutionStatus(
  workspace?: string,
): Promise<EvolutionStatusResponse> {
  const params = new URLSearchParams()
  if (workspace && workspace.trim() !== "") {
    params.set("workspace", workspace.trim())
  }
  const query = params.toString()
  return requestJson<EvolutionStatusResponse>(
    query === "" ? "/api/evolution/status" : `/api/evolution/status?${query}`,
  )
}

export async function runEvolutionColdPath(
  workspace?: string,
): Promise<EvolutionRunResponse> {
  return requestJson<EvolutionRunResponse>("/api/evolution/run", {
    method: "POST",
    body: JSON.stringify(
      workspace && workspace.trim() !== ""
        ? { workspace: workspace.trim() }
        : {},
    ),
  })
}

export async function listEvolutionBackups(
  skill?: string,
  workspace?: string,
): Promise<EvolutionBackupsResponse> {
  const params = new URLSearchParams()
  if (skill && skill.trim() !== "") {
    params.set("skill", skill.trim())
  }
  if (workspace && workspace.trim() !== "") {
    params.set("workspace", workspace.trim())
  }
  const query = params.toString()
  return requestJson<EvolutionBackupsResponse>(
    query === "" ? "/api/evolution/backups" : `/api/evolution/backups?${query}`,
  )
}

export async function previewEvolutionRollback(input: {
  skill_name: string
  backup_id?: string
  workspace?: string
}): Promise<EvolutionRollbackPreview> {
  return requestJson<EvolutionRollbackPreview>(
    "/api/evolution/rollback/preview",
    {
      method: "POST",
      body: JSON.stringify(input),
    },
  )
}

export async function rollbackEvolutionSkill(
  input: EvolutionRollbackRequest,
): Promise<EvolutionRollbackResult> {
  return requestJson<EvolutionRollbackResult>("/api/evolution/rollback", {
    method: "POST",
    body: JSON.stringify(input),
  })
}
