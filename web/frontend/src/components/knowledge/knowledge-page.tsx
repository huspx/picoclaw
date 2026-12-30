import { IconRefresh } from "@tabler/icons-react"
import { useCallback, useEffect, useState } from "react"
import { useTranslation } from "react-i18next"

import {
  type CreateKnowledgeCollectionPayload,
  type KnowledgeCollection,
  type KnowledgeDocument,
  type KnowledgeRebuildReport,
  type KnowledgeStats,
  type UploadKnowledgeDocumentPayload,
  knowledgeApi,
} from "@/api/knowledge"
import { PageHeader } from "@/components/page-header"
import { Button } from "@/components/ui/button"

import { KnowledgeCollectionsPanel } from "./knowledge-collections-panel"
import { KnowledgeDocumentsPanel } from "./knowledge-documents-panel"
import { KnowledgeSearchPanel } from "./knowledge-search-panel"
import { KnowledgeSettingsPanel } from "./knowledge-settings-panel"
import { KnowledgeStatsBar } from "./knowledge-stats-bar"

export function KnowledgePage() {
  const { t } = useTranslation()
  const [stats, setStats] = useState<KnowledgeStats | null>(null)
  const [collections, setCollections] = useState<KnowledgeCollection[]>([])
  const [documents, setDocuments] = useState<KnowledgeDocument[]>([])
  const [selectedCollectionId, setSelectedCollectionId] = useState("")

  const [isLoading, setIsLoading] = useState(true)
  const [isDocsLoading, setIsDocsLoading] = useState(false)
  const [isCreatingCollection, setIsCreatingCollection] = useState(false)
  const [isDeletingCollection, setIsDeletingCollection] = useState(false)
  const [isUploading, setIsUploading] = useState(false)
  const [isDeletingDocument, setIsDeletingDocument] = useState(false)
  const [isBackfilling, setIsBackfilling] = useState(false)
  const [isRebuilding, setIsRebuilding] = useState(false)

  const [error, setError] = useState("")
  const [notice, setNotice] = useState("")
  const [rebuildReport, setRebuildReport] =
    useState<KnowledgeRebuildReport | null>(null)

  const loadDocuments = useCallback(
    async (collectionId: string, signal?: AbortSignal) => {
      setIsDocsLoading(true)
      try {
        const res = await knowledgeApi.listDocuments(
          collectionId || undefined,
          signal,
        )
        if (!signal?.aborted) {
          setDocuments(res.documents ?? [])
        }
      } catch (err) {
        if (signal?.aborted) return
        setError(
          err instanceof Error
            ? err.message
            : t("knowledge.errors.load_documents"),
        )
      } finally {
        if (!signal?.aborted) {
          setIsDocsLoading(false)
        }
      }
    },
    [t],
  )

  const refreshAll = useCallback(
    async (collectionId: string, signal?: AbortSignal) => {
      setIsLoading(true)
      try {
        const [statsRes, colsRes, docsRes] = await Promise.all([
          knowledgeApi.getStats(signal),
          knowledgeApi.listCollections(signal),
          knowledgeApi.listDocuments(collectionId || undefined, signal),
        ])
        if (signal?.aborted) return
        setStats(statsRes)
        setCollections(colsRes.collections ?? [])
        setDocuments(docsRes.documents ?? [])
      } catch (err) {
        if (signal?.aborted) return
        setError(
          err instanceof Error ? err.message : t("knowledge.errors.load_all"),
        )
      } finally {
        if (!signal?.aborted) {
          setIsLoading(false)
        }
      }
    },
    [t],
  )

  useEffect(() => {
    const controller = new AbortController()
    void refreshAll("", controller.signal)
    return () => controller.abort()
  }, [refreshAll])

  const handleSelectCollection = (collectionId: string) => {
    setSelectedCollectionId(collectionId)
    setError("")
    void loadDocuments(collectionId)
  }

  const handleRefresh = () => {
    setError("")
    setNotice("")
    void refreshAll(selectedCollectionId)
  }

  const handleCreateCollection = async (
    payload: CreateKnowledgeCollectionPayload,
  ): Promise<boolean> => {
    setIsCreatingCollection(true)
    setError("")
    setNotice("")
    try {
      const created = await knowledgeApi.createCollection(payload)
      setNotice(
        t("knowledge.collections.create_success", { name: created.name }),
      )
      await refreshAll(selectedCollectionId)
      return true
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message
          : t("knowledge.collections.create_error"),
      )
      return false
    } finally {
      setIsCreatingCollection(false)
    }
  }

  const handleDeleteCollection = async (id: string) => {
    setIsDeletingCollection(true)
    setError("")
    setNotice("")
    try {
      await knowledgeApi.deleteCollection(id)
      const nextCollectionId =
        selectedCollectionId === id ? "" : selectedCollectionId
      setSelectedCollectionId(nextCollectionId)
      setNotice(t("knowledge.collections.delete_success"))
      await refreshAll(nextCollectionId)
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message
          : t("knowledge.collections.delete_error"),
      )
    } finally {
      setIsDeletingCollection(false)
    }
  }

  const handleUploadDocument = async (
    payload: UploadKnowledgeDocumentPayload,
  ): Promise<boolean> => {
    setIsUploading(true)
    setError("")
    setNotice("")
    try {
      const created = await knowledgeApi.uploadDocument(payload)
      setNotice(
        t("knowledge.documents.upload_success", {
          title: created.title || created.source_path,
        }),
      )
      await refreshAll(selectedCollectionId)
      return true
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message
          : t("knowledge.documents.upload_error"),
      )
      return false
    } finally {
      setIsUploading(false)
    }
  }

  const handleDeleteDocument = async (id: string) => {
    setIsDeletingDocument(true)
    setError("")
    setNotice("")
    try {
      await knowledgeApi.deleteDocument(id)
      setNotice(t("knowledge.documents.delete_success"))
      await refreshAll(selectedCollectionId)
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message
          : t("knowledge.documents.delete_error"),
      )
    } finally {
      setIsDeletingDocument(false)
    }
  }

  const handleBackfillEmbeddings = async () => {
    setIsBackfilling(true)
    setError("")
    setNotice("")
    try {
      const result = await knowledgeApi.backfillEmbeddings()
      setNotice(
        t("knowledge.documents.backfill_success", {
          model: result.model,
          processed: result.processed,
          remaining: result.remaining,
        }),
      )
      await refreshAll(selectedCollectionId)
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message
          : t("knowledge.documents.backfill_error"),
      )
    } finally {
      setIsBackfilling(false)
    }
  }

  const handleRebuild = async () => {
    setIsRebuilding(true)
    setError("")
    setNotice("")
    try {
      const report = await knowledgeApi.rebuild()
      setRebuildReport(report)
      setNotice(
        t("knowledge.rebuild.success", {
          restored: report.restored,
          failed: report.failed,
        }),
      )
      await refreshAll(selectedCollectionId)
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("knowledge.rebuild.error"),
      )
    } finally {
      setIsRebuilding(false)
    }
  }

  return (
    <div className="flex h-full min-h-0 flex-col">
      <PageHeader title={t("knowledge.title")}>
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={isLoading}
          onClick={handleRefresh}
        >
          <IconRefresh
            className={`size-4 ${isLoading ? "animate-spin" : ""}`}
          />
          {t("knowledge.refresh")}
        </Button>
      </PageHeader>

      <div className="min-h-0 flex-1 [scrollbar-gutter:stable] overflow-y-auto">
        <div className="mx-auto flex w-full max-w-6xl flex-col gap-5 p-6 pb-20">
          <p className="text-muted-foreground text-sm">
            {t("knowledge.description")}
          </p>

          {error && (
            <div className="rounded-lg bg-red-500/10 p-3 text-sm text-red-600 dark:text-red-400">
              {error}
            </div>
          )}
          {notice && (
            <div className="rounded-lg bg-emerald-500/10 p-3 text-sm text-emerald-700 dark:text-emerald-300">
              {notice}
            </div>
          )}

          <KnowledgeStatsBar
            stats={stats}
            isLoading={isLoading}
            isRebuilding={isRebuilding}
            rebuildReport={rebuildReport}
            onRebuild={() => {
              void handleRebuild()
            }}
          />

          <KnowledgeSettingsPanel onSaved={handleRefresh} />

          <div className="grid gap-5 lg:grid-cols-[280px_1fr]">
            <KnowledgeCollectionsPanel
              collections={collections}
              selectedCollectionId={selectedCollectionId}
              isCreating={isCreatingCollection}
              isDeleting={isDeletingCollection}
              onSelectCollection={handleSelectCollection}
              onCreateCollection={handleCreateCollection}
              onDeleteCollection={handleDeleteCollection}
            />
            <div className="flex min-w-0 flex-col gap-5">
              <KnowledgeDocumentsPanel
                collections={collections}
                documents={documents}
                selectedCollectionId={selectedCollectionId}
                maxFileSizeMB={stats?.max_file_size_mb ?? 20}
                embeddingModel={stats?.embedding_model ?? ""}
                isLoading={isLoading || isDocsLoading}
                isUploading={isUploading}
                isDeleting={isDeletingDocument}
                isBackfilling={isBackfilling}
                onUploadDocument={handleUploadDocument}
                onDeleteDocument={handleDeleteDocument}
                onBackfillEmbeddings={handleBackfillEmbeddings}
              />
              <KnowledgeSearchPanel
                collections={collections}
                defaultTopK={stats?.top_k ?? 5}
              />
            </div>
          </div>
        </div>
      </div>
    </div>
  )
}
