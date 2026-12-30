import { requestJson } from "@/api/http"

export type KnowledgeVisibility = "shared" | "private"

export interface KnowledgeStats {
  collections: number
  documents: number
  chunks: number
  embeddings: number
  total_bytes: number
  fts_tokenizer: string
  fts_mode: string
  needs_rebuild: boolean
  pending_rebuild_count: number
  db_exists: boolean
  enabled: boolean
  db_path: string
  embedding_model: string
  max_file_size_mb: number
  max_total_size_mb: number
  top_k: number
  min_score: number
}

export interface KnowledgeCollection {
  id: string
  name: string
  visibility: KnowledgeVisibility
  doc_count: number
  created_at: string
  updated_at: string
}

export interface KnowledgeCollectionsResponse {
  collections: KnowledgeCollection[]
}

export interface CreateKnowledgeCollectionPayload {
  name: string
  visibility: KnowledgeVisibility
}

export interface KnowledgeDocument {
  id: string
  collection_id: string
  title: string
  source_type: string
  source_path: string
  stored_path: string
  mime_type: string
  size_bytes: number
  content_hash: string
  status: string
  chunk_count: number
  error_msg?: string
  created_at: string
  updated_at: string
}

export interface KnowledgeDocumentsResponse {
  documents: KnowledgeDocument[]
}

export interface UploadKnowledgeDocumentPayload {
  file: File | Blob
  filename?: string
  collection_id?: string
  title?: string
  visibility?: KnowledgeVisibility
}

export interface KnowledgeDeleteResponse {
  ok: boolean
  id: string
}

export interface KnowledgeSearchPayload {
  query: string
  collection_id?: string
  top_k?: number
  min_score?: number
  include_private?: boolean
}

export interface KnowledgeSearchResult {
  chunk_id: string
  doc_id: string
  collection_id: string
  collection_name: string
  visibility: KnowledgeVisibility
  title: string
  source_path: string
  heading: string
  snippet: string
  score: number
  chunk_index: number
  lexical_score: number
  semantic_score: number
}

export interface KnowledgeSearchResponse {
  results: KnowledgeSearchResult[]
  used_embeddings: boolean
}

export interface KnowledgeBackfillResponse {
  model: string
  processed: number
  remaining: number
}

export interface KnowledgeRebuildReport {
  total_manifest_docs: number
  restored: number
  skipped: number
  failed: number
  errors?: string[]
}

export interface KnowledgeSettings {
  enabled: boolean
  db_path: string
  embedding_model: string
  inherited_embedding_model: string
  effective_embedding_model: string
  max_file_size_mb: number
  max_total_size_mb: number
  top_k: number
  min_score: number
}

export interface UpdateKnowledgeSettingsPayload {
  db_path?: string
  embedding_model?: string
  max_file_size_mb?: number
  max_total_size_mb?: number
  top_k?: number
  min_score?: number
}

export const knowledgeApi = {
  getStats: (signal?: AbortSignal) =>
    requestJson<KnowledgeStats>("/api/knowledge/stats", { signal }),

  getSettings: (signal?: AbortSignal) =>
    requestJson<KnowledgeSettings>("/api/knowledge/settings", { signal }),

  updateSettings: (payload: UpdateKnowledgeSettingsPayload) =>
    requestJson<KnowledgeSettings>("/api/knowledge/settings", {
      method: "PUT",
      body: JSON.stringify(payload),
    }),

  listCollections: (signal?: AbortSignal) =>
    requestJson<KnowledgeCollectionsResponse>("/api/knowledge/collections", {
      signal,
    }),

  createCollection: (payload: CreateKnowledgeCollectionPayload) =>
    requestJson<KnowledgeCollection>("/api/knowledge/collections", {
      method: "POST",
      body: JSON.stringify(payload),
    }),

  deleteCollection: (id: string) =>
    requestJson<KnowledgeDeleteResponse>(
      `/api/knowledge/collections/${encodeURIComponent(id)}`,
      { method: "DELETE" },
    ),

  listDocuments: (collectionId?: string, signal?: AbortSignal) => {
    const query = collectionId?.trim()
      ? `?collection_id=${encodeURIComponent(collectionId.trim())}`
      : ""
    return requestJson<KnowledgeDocumentsResponse>(
      `/api/knowledge/documents${query}`,
      { signal },
    )
  },

  uploadDocument: (payload: UploadKnowledgeDocumentPayload) => {
    const form = new FormData()
    if (payload.filename) {
      form.append("file", payload.file, payload.filename)
    } else {
      form.append("file", payload.file)
    }
    const collectionId = payload.collection_id?.trim()
    if (collectionId) {
      form.append("collection_id", collectionId)
    }
    const title = payload.title?.trim()
    if (title) {
      form.append("title", title)
    }
    if (payload.visibility) {
      form.append("visibility", payload.visibility)
    }
    return requestJson<KnowledgeDocument>("/api/knowledge/documents/upload", {
      method: "POST",
      body: form,
    })
  },

  deleteDocument: (id: string) =>
    requestJson<KnowledgeDeleteResponse>(
      `/api/knowledge/documents/${encodeURIComponent(id)}`,
      { method: "DELETE" },
    ),

  search: (payload: KnowledgeSearchPayload, signal?: AbortSignal) =>
    requestJson<KnowledgeSearchResponse>("/api/knowledge/search", {
      method: "POST",
      body: JSON.stringify(payload),
      signal,
    }),

  backfillEmbeddings: () =>
    requestJson<KnowledgeBackfillResponse>(
      "/api/knowledge/embeddings/backfill",
      {
        method: "POST",
      },
    ),

  rebuild: () =>
    requestJson<KnowledgeRebuildReport>("/api/knowledge/rebuild", {
      method: "POST",
    }),
}
