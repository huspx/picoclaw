import assert from "node:assert/strict"
import { afterEach, beforeEach, describe, it } from "node:test"

import { knowledgeApi } from "@/api/knowledge"
import {
  buildKnowledgeSearchPayload,
  formatBytes,
  formatScore,
  getFileExtension,
  shouldShowRebuildBanner,
  validateCollectionName,
  validateKnowledgeFile,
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
})
