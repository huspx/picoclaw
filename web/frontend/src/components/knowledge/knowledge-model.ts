import type {
  KnowledgeSearchPayload,
  KnowledgeSettings,
  KnowledgeStats,
  UpdateKnowledgeSettingsPayload,
} from "@/api/knowledge"

// Keep strictly aligned with pkg/knowledge/ingest.go supportedTextExtensions & supportedOfficeExtensions.
export const SUPPORTED_KNOWLEDGE_EXTENSIONS = [
  ".md",
  ".markdown",
  ".txt",
  ".csv",
  ".json",
  ".yaml",
  ".yml",
  ".go",
  ".py",
  ".js",
  ".ts",
  ".tsx",
  ".jsx",
  ".rs",
  ".java",
  ".c",
  ".h",
  ".cpp",
  ".sh",
  ".sql",
  ".html",
  ".xml",
  ".docx",
  ".xlsx",
  ".pptx",
] as const

const SUPPORTED_EXTENSION_SET = new Set<string>(SUPPORTED_KNOWLEDGE_EXTENSIONS)

export const KNOWLEDGE_FILE_ACCEPT = SUPPORTED_KNOWLEDGE_EXTENSIONS.join(",")

export const MAX_COLLECTION_NAME_LENGTH = 120
export const MAX_KNOWLEDGE_SEARCH_TOP_K = 50
export const DEFAULT_MAX_FILE_SIZE_MB = 20
export const MIN_KNOWLEDGE_FILE_SIZE_MB = 1
export const MAX_KNOWLEDGE_FILE_SIZE_MB = 512
export const MIN_KNOWLEDGE_TOTAL_SIZE_MB = 1
export const MAX_KNOWLEDGE_TOTAL_SIZE_MB = 102400
export const MIN_KNOWLEDGE_TOP_K = 1
export const MIN_KNOWLEDGE_MIN_SCORE = 0.01
export const MAX_KNOWLEDGE_MIN_SCORE = 1

export type KnowledgeFileValidationResult =
  | { ok: true; extension: string }
  | {
      ok: false
      code: "empty_file" | "unsupported_extension" | "file_too_large"
      extension?: string
      maxBytes?: number
    }

export type CollectionNameValidationResult =
  { ok: true; value: string } | { ok: false; code: "required" | "too_long" }

export function getFileExtension(filename: string): string {
  const trimmed = filename.trim()
  const base = trimmed.split(/[/\\]/).pop() ?? trimmed
  const dotIdx = base.lastIndexOf(".")
  if (dotIdx <= 0 || dotIdx === base.length - 1) {
    return ""
  }
  return base.slice(dotIdx).toLowerCase()
}

export function validateKnowledgeFile(
  file: { name: string; size: number },
  maxFileSizeMB: number,
): KnowledgeFileValidationResult {
  const extension = getFileExtension(file.name)
  if (!extension || !SUPPORTED_EXTENSION_SET.has(extension)) {
    return {
      ok: false,
      code: "unsupported_extension",
      extension,
    }
  }
  if (!Number.isFinite(file.size) || file.size <= 0) {
    return { ok: false, code: "empty_file", extension }
  }
  const effectiveMaxMB =
    Number.isFinite(maxFileSizeMB) && maxFileSizeMB > 0
      ? maxFileSizeMB
      : DEFAULT_MAX_FILE_SIZE_MB
  const maxBytes = effectiveMaxMB * 1024 * 1024
  if (file.size > maxBytes) {
    return {
      ok: false,
      code: "file_too_large",
      extension,
      maxBytes,
    }
  }
  return { ok: true, extension }
}

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) {
    return "0 B"
  }
  const units = ["B", "KB", "MB", "GB", "TB"]
  let value = bytes
  let unitIndex = 0
  while (value >= 1024 && unitIndex < units.length - 1) {
    value /= 1024
    unitIndex += 1
  }
  if (unitIndex === 0) {
    return `${Math.round(value)} B`
  }
  return `${value >= 10 ? value.toFixed(1) : value.toFixed(2)} ${units[unitIndex]}`
}

export function formatScore(score: number): string {
  if (!Number.isFinite(score)) {
    return "0.000"
  }
  return score.toFixed(3)
}

export function validateCollectionName(
  rawName: string,
): CollectionNameValidationResult {
  const value = rawName.trim()
  if (!value) {
    return { ok: false, code: "required" }
  }
  if (value.length > MAX_COLLECTION_NAME_LENGTH) {
    return { ok: false, code: "too_long" }
  }
  return { ok: true, value }
}

export interface KnowledgeSearchFormInput {
  query: string
  collectionId?: string
  topK?: number
  minScore?: number
  includePrivate?: boolean
}

export function buildKnowledgeSearchPayload(
  input: KnowledgeSearchFormInput,
): KnowledgeSearchPayload {
  const payload: KnowledgeSearchPayload = {
    query: input.query.trim(),
  }
  const collectionId = input.collectionId?.trim()
  if (collectionId && collectionId !== "__all__") {
    payload.collection_id = collectionId
  }
  if (
    typeof input.topK === "number" &&
    Number.isFinite(input.topK) &&
    input.topK > 0
  ) {
    payload.top_k = Math.min(
      MAX_KNOWLEDGE_SEARCH_TOP_K,
      Math.max(1, Math.trunc(input.topK)),
    )
  }
  if (
    typeof input.minScore === "number" &&
    Number.isFinite(input.minScore) &&
    input.minScore > 0
  ) {
    payload.min_score = Math.min(1, input.minScore)
  }
  if (typeof input.includePrivate === "boolean") {
    payload.include_private = input.includePrivate
  }
  return payload
}

export function shouldShowRebuildBanner(
  stats:
    | Pick<KnowledgeStats, "needs_rebuild" | "pending_rebuild_count">
    | null
    | undefined,
): boolean {
  if (!stats) {
    return false
  }
  return Boolean(stats.needs_rebuild || stats.pending_rebuild_count > 0)
}

export type KnowledgeFTSDisplay =
  | { status: "uninitialized" }
  | { status: "degraded" }
  | { status: "ready"; tokenizer: string }

export function resolveKnowledgeFTSDisplay(
  stats: KnowledgeStats | null,
): KnowledgeFTSDisplay {
  if (!stats || !stats.db_exists) {
    return { status: "uninitialized" }
  }
  const mode = (stats.fts_mode || stats.fts_tokenizer || "")
    .trim()
    .toLowerCase()
  if (!mode || mode === "none") {
    return { status: "degraded" }
  }
  return { status: "ready", tokenizer: mode }
}

export interface KnowledgeSettingsFormDraft {
  db_path: string
  embedding_model: string
  max_file_size_mb: string
  max_total_size_mb: string
  top_k: string
  min_score: string
}

export type KnowledgeSettingsValidationCode =
  | "db_path_invalid"
  | "db_path_must_be_relative_db"
  | "max_file_size_invalid"
  | "max_total_size_invalid"
  | "max_total_size_lt_file_size"
  | "top_k_invalid"
  | "min_score_invalid"

export function knowledgeSettingsToDraft(
  settings: Pick<
    KnowledgeSettings,
    | "db_path"
    | "embedding_model"
    | "max_file_size_mb"
    | "max_total_size_mb"
    | "top_k"
    | "min_score"
  >,
): KnowledgeSettingsFormDraft {
  return {
    db_path: settings.db_path ?? "",
    embedding_model: settings.embedding_model ?? "",
    max_file_size_mb: String(settings.max_file_size_mb ?? ""),
    max_total_size_mb: String(settings.max_total_size_mb ?? ""),
    top_k: String(settings.top_k ?? ""),
    min_score: String(settings.min_score ?? ""),
  }
}

function parseStrictInteger(raw: string): number | null {
  const trimmed = raw.trim()
  if (!/^-?\d+$/.test(trimmed)) {
    return null
  }
  const value = Number(trimmed)
  if (!Number.isSafeInteger(value)) {
    return null
  }
  return value
}

function parseStrictNumber(raw: string): number | null {
  const trimmed = raw.trim()
  if (!trimmed) {
    return null
  }
  const value = Number(trimmed)
  if (!Number.isFinite(value)) {
    return null
  }
  return value
}

function validateKnowledgeDbPath(
  rawPath: string,
): KnowledgeSettingsValidationCode | null {
  if (rawPath.includes("\0")) {
    return "db_path_invalid"
  }
  const trimmed = rawPath.trim()
  if (!trimmed) {
    return null
  }
  if (trimmed.includes("\\") || trimmed.startsWith("/")) {
    return "db_path_must_be_relative_db"
  }
  if (/^[A-Za-z]:/.test(trimmed)) {
    return "db_path_must_be_relative_db"
  }
  const segments = trimmed.split("/")
  if (segments.some((seg) => seg === "..")) {
    return "db_path_must_be_relative_db"
  }
  if (!trimmed.toLowerCase().endsWith(".db") || trimmed.endsWith("/.db")) {
    return "db_path_must_be_relative_db"
  }
  return null
}

export function validateKnowledgeSettingsForm(
  draft: KnowledgeSettingsFormDraft,
): KnowledgeSettingsValidationCode[] {
  const errors: KnowledgeSettingsValidationCode[] = []

  const dbPathError = validateKnowledgeDbPath(draft.db_path)
  if (dbPathError) {
    errors.push(dbPathError)
  }

  const maxFileSize = parseStrictInteger(draft.max_file_size_mb)
  const fileSizeValid =
    maxFileSize !== null &&
    maxFileSize >= MIN_KNOWLEDGE_FILE_SIZE_MB &&
    maxFileSize <= MAX_KNOWLEDGE_FILE_SIZE_MB
  if (!fileSizeValid) {
    errors.push("max_file_size_invalid")
  }

  const maxTotalSize = parseStrictInteger(draft.max_total_size_mb)
  const totalSizeValid =
    maxTotalSize !== null &&
    maxTotalSize >= MIN_KNOWLEDGE_TOTAL_SIZE_MB &&
    maxTotalSize <= MAX_KNOWLEDGE_TOTAL_SIZE_MB
  if (!totalSizeValid) {
    errors.push("max_total_size_invalid")
  } else if (fileSizeValid && maxTotalSize < maxFileSize) {
    errors.push("max_total_size_lt_file_size")
  }

  const topK = parseStrictInteger(draft.top_k)
  if (
    topK === null ||
    topK < MIN_KNOWLEDGE_TOP_K ||
    topK > MAX_KNOWLEDGE_SEARCH_TOP_K
  ) {
    errors.push("top_k_invalid")
  }

  const minScore = parseStrictNumber(draft.min_score)
  if (
    minScore === null ||
    minScore < MIN_KNOWLEDGE_MIN_SCORE ||
    minScore > MAX_KNOWLEDGE_MIN_SCORE
  ) {
    errors.push("min_score_invalid")
  }

  return errors
}

export function buildKnowledgeSettingsPayload(
  draft: KnowledgeSettingsFormDraft,
): UpdateKnowledgeSettingsPayload {
  const payload: UpdateKnowledgeSettingsPayload = {
    db_path: draft.db_path.trim(),
    embedding_model: draft.embedding_model.trim(),
  }
  const maxFileSize = parseStrictInteger(draft.max_file_size_mb)
  if (maxFileSize !== null) {
    payload.max_file_size_mb = maxFileSize
  }
  const maxTotalSize = parseStrictInteger(draft.max_total_size_mb)
  if (maxTotalSize !== null) {
    payload.max_total_size_mb = maxTotalSize
  }
  const topK = parseStrictInteger(draft.top_k)
  if (topK !== null) {
    payload.top_k = topK
  }
  const minScore = parseStrictNumber(draft.min_score)
  if (minScore !== null) {
    payload.min_score = minScore
  }
  return payload
}
