import type { KnowledgeSearchPayload, KnowledgeStats } from "@/api/knowledge"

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
