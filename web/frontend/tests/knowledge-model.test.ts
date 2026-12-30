import assert from "node:assert/strict"
import { afterEach, beforeEach, describe, it } from "node:test"

import { type KnowledgeStats, knowledgeApi } from "@/api/knowledge"
import {
  buildKnowledgeSearchPayload,
  buildKnowledgeSettingsPayload,
  formatBytes,
  formatScore,
  getFileExtension,
  knowledgeSettingsToDraft,
  resolveKnowledgeFTSDisplay,
  shouldShowRebuildBanner,
  validateCollectionName,
  validateKnowledgeFile,
  validateKnowledgeSettingsForm,
} from "@/components/knowledge/knowledge-model"

type RecordedRequest = {
  url: string
  init?: RequestInit
}

const originalFetch = globalThis.fetch

describe("knowledge-model", () => {
  it("extracts normalized lowercase file extensions", () => {
    assert.equal(getFileExtension("README.MD"), ".md")
    assert.equal(getFileExtension("dir/sub/report.Docx"), ".docx")
    assert.equal(getFileExtension("C:\\docs\\sheet.xlsx"), ".xlsx")
    assert.equal(getFileExtension(".env"), "")
    assert.equal(getFileExtension("Makefile"), "")
    assert.equal(getFileExtension("trailing."), "")
  })

  it("validates supported extensions, non-empty files, and max size limits", () => {
    assert.deepEqual(
      validateKnowledgeFile({ name: "guide.md", size: 1024 }, 20),
      { ok: true, extension: ".md" },
    )
    assert.deepEqual(
      validateKnowledgeFile({ name: "spec.docx", size: 2048 }, 20),
      { ok: true, extension: ".docx" },
    )
    assert.deepEqual(
      validateKnowledgeFile({ name: "deck.pptx", size: 4096 }, 20),
      { ok: true, extension: ".pptx" },
    )
    assert.deepEqual(
      validateKnowledgeFile({ name: "main.go", size: 512 }, 20),
      { ok: true, extension: ".go" },
    )

    assert.deepEqual(
      validateKnowledgeFile({ name: "archive.zip", size: 100 }, 20),
      { ok: false, code: "unsupported_extension", extension: ".zip" },
    )
    assert.deepEqual(
      validateKnowledgeFile({ name: "notes.log", size: 100 }, 20),
      { ok: false, code: "unsupported_extension", extension: ".log" },
    )
    assert.deepEqual(
      validateKnowledgeFile({ name: "empty.txt", size: 0 }, 20),
      {
        ok: false,
        code: "empty_file",
        extension: ".txt",
      },
    )
    assert.deepEqual(
      validateKnowledgeFile({ name: "big.md", size: 6 * 1024 * 1024 }, 5),
      {
        ok: false,
        code: "file_too_large",
        extension: ".md",
        maxBytes: 5 * 1024 * 1024,
      },
    )
  })

  it("formats byte sizes and relevance scores cleanly", () => {
    assert.equal(formatBytes(0), "0 B")
    assert.equal(formatBytes(-5), "0 B")
    assert.equal(formatBytes(512), "512 B")
    assert.equal(formatBytes(1024), "1.00 KB")
    assert.equal(formatBytes(12 * 1024), "12.0 KB")
    assert.equal(formatBytes(2.5 * 1024 * 1024), "2.50 MB")

    assert.equal(formatScore(0.87654), "0.877")
    assert.equal(formatScore(0), "0.000")
    assert.equal(formatScore(Number.NaN), "0.000")
  })

  it("validates collection names", () => {
    assert.deepEqual(validateCollectionName("   "), {
      ok: false,
      code: "required",
    })
    assert.deepEqual(validateCollectionName("a".repeat(121)), {
      ok: false,
      code: "too_long",
    })
    assert.deepEqual(validateCollectionName("  Product Docs  "), {
      ok: true,
      value: "Product Docs",
    })
  })

  it("builds normalized search payloads", () => {
    assert.deepEqual(
      buildKnowledgeSearchPayload({
        query: "  deploy steps  ",
        collectionId: "__all__",
        topK: 99,
        minScore: 1.5,
        includePrivate: false,
      }),
      {
        query: "deploy steps",
        top_k: 50,
        min_score: 1,
        include_private: false,
      },
    )

    assert.deepEqual(
      buildKnowledgeSearchPayload({
        query: "api",
        collectionId: " col-1 ",
        topK: 8,
        minScore: 0,
        includePrivate: true,
      }),
      {
        query: "api",
        collection_id: "col-1",
        top_k: 8,
        include_private: true,
      },
    )
  })

  it("detects when rebuild banner should be displayed", () => {
    assert.equal(shouldShowRebuildBanner(null), false)
    assert.equal(
      shouldShowRebuildBanner({
        needs_rebuild: false,
        pending_rebuild_count: 0,
      }),
      false,
    )
    assert.equal(
      shouldShowRebuildBanner({
        needs_rebuild: true,
        pending_rebuild_count: 0,
      }),
      true,
    )
    assert.equal(
      shouldShowRebuildBanner({
        needs_rebuild: false,
        pending_rebuild_count: 3,
      }),
      true,
    )
  })

  it("resolves three-state knowledge FTS display status", () => {
    const makeStats = (
      overrides?: Partial<KnowledgeStats>,
    ): KnowledgeStats => ({
      collections: 0,
      documents: 0,
      chunks: 0,
      embeddings: 0,
      total_bytes: 0,
      fts_tokenizer: "",
      fts_mode: "",
      needs_rebuild: false,
      pending_rebuild_count: 0,
      db_exists: true,
      enabled: true,
      db_path: "knowledge/rag.db",
      embedding_model: "",
      max_file_size_mb: 20,
      max_total_size_mb: 512,
      top_k: 5,
      min_score: 0.15,
      ...overrides,
    })

    assert.deepEqual(resolveKnowledgeFTSDisplay(null), {
      status: "uninitialized",
    })
    assert.deepEqual(
      resolveKnowledgeFTSDisplay(makeStats({ db_exists: false })),
      {
        status: "uninitialized",
      },
    )
    assert.deepEqual(
      resolveKnowledgeFTSDisplay(
        makeStats({ db_exists: true, fts_mode: "", fts_tokenizer: "" }),
      ),
      { status: "degraded" },
    )
    assert.deepEqual(
      resolveKnowledgeFTSDisplay(
        makeStats({ db_exists: true, fts_mode: "  NONE  ", fts_tokenizer: "" }),
      ),
      { status: "degraded" },
    )
    assert.deepEqual(
      resolveKnowledgeFTSDisplay(
        makeStats({
          db_exists: true,
          fts_mode: "trigram",
          fts_tokenizer: "unicode61",
        }),
      ),
      { status: "ready", tokenizer: "trigram" },
    )
    assert.deepEqual(
      resolveKnowledgeFTSDisplay(
        makeStats({
          db_exists: true,
          fts_mode: "",
          fts_tokenizer: "Unicode61",
        }),
      ),
      { status: "ready", tokenizer: "unicode61" },
    )
  })

  it("converts knowledge settings to form draft and back to payload", () => {
    const draft = knowledgeSettingsToDraft({
      db_path: "knowledge/rag.db",
      embedding_model: "text-embedding-3-small",
      max_file_size_mb: 25,
      max_total_size_mb: 1024,
      top_k: 8,
      min_score: 0.2,
    })

    assert.deepEqual(draft, {
      db_path: "knowledge/rag.db",
      embedding_model: "text-embedding-3-small",
      max_file_size_mb: "25",
      max_total_size_mb: "1024",
      top_k: "8",
      min_score: "0.2",
    })

    assert.deepEqual(
      buildKnowledgeSettingsPayload({
        db_path: "  knowledge/custom.db  ",
        embedding_model: "  bge-m3  ",
        max_file_size_mb: "32",
        max_total_size_mb: "2048",
        top_k: "10",
        min_score: "0.35",
      }),
      {
        db_path: "knowledge/custom.db",
        embedding_model: "bge-m3",
        max_file_size_mb: 32,
        max_total_size_mb: 2048,
        top_k: 10,
        min_score: 0.35,
      },
    )
  })

  it("validates knowledge settings form fields strictly", () => {
    const validDraft = {
      db_path: "knowledge/rag.db",
      embedding_model: "",
      max_file_size_mb: "20",
      max_total_size_mb: "512",
      top_k: "5",
      min_score: "0.15",
    }

    assert.deepEqual(validateKnowledgeSettingsForm(validDraft), [])
    assert.deepEqual(
      validateKnowledgeSettingsForm({ ...validDraft, db_path: "   " }),
      [],
    )
    assert.deepEqual(
      validateKnowledgeSettingsForm({
        ...validDraft,
        max_file_size_mb: "512",
        max_total_size_mb: "512",
        top_k: "50",
        min_score: "1",
      }),
      [],
    )
    assert.deepEqual(
      validateKnowledgeSettingsForm({
        ...validDraft,
        max_file_size_mb: "1",
        max_total_size_mb: "1",
        top_k: "1",
        min_score: "0.01",
      }),
      [],
    )

    assert.deepEqual(
      validateKnowledgeSettingsForm({ ...validDraft, db_path: "/abs/rag.db" }),
      ["db_path_must_be_relative_db"],
    )
    assert.deepEqual(
      validateKnowledgeSettingsForm({ ...validDraft, db_path: "../rag.db" }),
      ["db_path_must_be_relative_db"],
    )
    assert.deepEqual(
      validateKnowledgeSettingsForm({
        ...validDraft,
        db_path: "knowledge\\rag.db",
      }),
      ["db_path_must_be_relative_db"],
    )
    assert.deepEqual(
      validateKnowledgeSettingsForm({
        ...validDraft,
        db_path: "C:/data/rag.db",
      }),
      ["db_path_must_be_relative_db"],
    )
    assert.deepEqual(
      validateKnowledgeSettingsForm({ ...validDraft, db_path: "bad\0.db" }),
      ["db_path_invalid"],
    )
    assert.deepEqual(
      validateKnowledgeSettingsForm({ ...validDraft, db_path: "rag.sqlite" }),
      ["db_path_must_be_relative_db"],
    )
    assert.deepEqual(
      validateKnowledgeSettingsForm({ ...validDraft, db_path: "dir/.db" }),
      ["db_path_must_be_relative_db"],
    )

    assert.deepEqual(
      validateKnowledgeSettingsForm({
        ...validDraft,
        max_file_size_mb: "0",
        max_total_size_mb: "102401",
        top_k: "51",
        min_score: "0.009",
      }),
      [
        "max_file_size_invalid",
        "max_total_size_invalid",
        "top_k_invalid",
        "min_score_invalid",
      ],
    )
    assert.deepEqual(
      validateKnowledgeSettingsForm({
        ...validDraft,
        max_file_size_mb: "10.5",
        max_total_size_mb: "512",
        top_k: "5.2",
        min_score: "abc",
      }),
      ["max_file_size_invalid", "top_k_invalid", "min_score_invalid"],
    )
    assert.deepEqual(
      validateKnowledgeSettingsForm({
        ...validDraft,
        max_file_size_mb: "100",
        max_total_size_mb: "50",
        min_score: "1.01",
      }),
      ["max_total_size_lt_file_size", "min_score_invalid"],
    )
  })
})

describe("knowledgeApi", () => {
  let requests: RecordedRequest[]

  beforeEach(() => {
    requests = []
    globalThis.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
      requests.push({ url: String(input), init })
      return new Response("{}", { status: 200 })
    }
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
  })

  it("encodes IDs and query parameters accurately", async () => {
    const specialId = "col/1?a#b"
    const encoded = encodeURIComponent(specialId)

    await knowledgeApi.listDocuments(specialId)
    await knowledgeApi.deleteCollection(specialId)
    await knowledgeApi.deleteDocument(specialId)
    await knowledgeApi.createCollection({ name: "Team", visibility: "shared" })
    await knowledgeApi.search({ query: "hello", top_k: 5 })
    await knowledgeApi.backfillEmbeddings()
    await knowledgeApi.rebuild()

    assert.equal(
      requests[0].url,
      `/api/knowledge/documents?collection_id=${encoded}`,
    )
    assert.equal(requests[1].url, `/api/knowledge/collections/${encoded}`)
    assert.equal(requests[1].init?.method, "DELETE")
    assert.equal(requests[2].url, `/api/knowledge/documents/${encoded}`)
    assert.equal(requests[2].init?.method, "DELETE")
    assert.equal(requests[3].url, "/api/knowledge/collections")
    assert.equal(requests[3].init?.method, "POST")
    assert.deepEqual(JSON.parse(String(requests[3].init?.body)), {
      name: "Team",
      visibility: "shared",
    })
    assert.equal(requests[4].url, "/api/knowledge/search")
    assert.equal(requests[5].url, "/api/knowledge/embeddings/backfill")
    assert.equal(requests[6].url, "/api/knowledge/rebuild")
  })

  it("uploads multipart FormData without overriding Content-Type boundary", async () => {
    const blob = new Blob(["# Hello"], { type: "text/markdown" })
    await knowledgeApi.uploadDocument({
      file: blob,
      filename: "hello.md",
      collection_id: "col-1",
      title: "Hello Doc",
      visibility: "private",
    })

    assert.equal(requests.length, 1)
    assert.equal(requests[0].url, "/api/knowledge/documents/upload")
    assert.equal(requests[0].init?.method, "POST")
    assert.equal(
      new Headers(requests[0].init?.headers).get("Content-Type"),
      null,
    )
    const body = requests[0].init?.body
    assert.ok(body instanceof FormData)
    assert.equal(body.get("collection_id"), "col-1")
    assert.equal(body.get("title"), "Hello Doc")
    assert.equal(body.get("visibility"), "private")
    const uploadedFile = body.get("file")
    assert.ok(uploadedFile instanceof Blob)
  })

  it("loads and updates knowledge settings via JSON endpoints", async () => {
    const controller = new AbortController()
    await knowledgeApi.getSettings(controller.signal)
    await knowledgeApi.updateSettings({
      db_path: "knowledge/rag.db",
      embedding_model: "",
      max_file_size_mb: 30,
      max_total_size_mb: 1024,
      top_k: 6,
      min_score: 0.25,
    })

    assert.equal(requests.length, 2)
    assert.equal(requests[0].url, "/api/knowledge/settings")
    assert.equal(requests[0].init?.method, undefined)
    assert.equal(requests[0].init?.signal, controller.signal)
    assert.equal(requests[1].url, "/api/knowledge/settings")
    assert.equal(requests[1].init?.method, "PUT")
    assert.deepEqual(JSON.parse(String(requests[1].init?.body)), {
      db_path: "knowledge/rag.db",
      embedding_model: "",
      max_file_size_mb: 30,
      max_total_size_mb: 1024,
      top_k: 6,
      min_score: 0.25,
    })
  })
})
