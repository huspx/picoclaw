import { IconRefresh, IconTrash, IconUpload } from "@tabler/icons-react"
import { useEffect, useRef, useState } from "react"
import { useTranslation } from "react-i18next"

import type {
  KnowledgeCollection,
  KnowledgeDocument,
  UploadKnowledgeDocumentPayload,
} from "@/api/knowledge"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import { ConfirmDialog } from "@/components/ui/confirm-dialog"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { cn } from "@/lib/utils"

import {
  DEFAULT_MAX_FILE_SIZE_MB,
  KNOWLEDGE_FILE_ACCEPT,
  SUPPORTED_KNOWLEDGE_EXTENSIONS,
  formatBytes,
  validateKnowledgeFile,
} from "./knowledge-model"

const DEFAULT_COLLECTION_OPTION = "__default__"

interface KnowledgeDocumentsPanelProps {
  collections: KnowledgeCollection[]
  documents: KnowledgeDocument[]
  selectedCollectionId: string
  maxFileSizeMB: number
  embeddingModel: string
  isLoading: boolean
  isUploading: boolean
  isDeleting: boolean
  isBackfilling: boolean
  onUploadDocument: (
    payload: UploadKnowledgeDocumentPayload,
  ) => Promise<boolean>
  onDeleteDocument: (id: string) => Promise<void>
  onBackfillEmbeddings: () => Promise<void>
}

export function KnowledgeDocumentsPanel({
  collections,
  documents,
  selectedCollectionId,
  maxFileSizeMB,
  embeddingModel,
  isLoading,
  isUploading,
  isDeleting,
  isBackfilling,
  onUploadDocument,
  onDeleteDocument,
  onBackfillEmbeddings,
}: KnowledgeDocumentsPanelProps) {
  const { t } = useTranslation()
  const fileInputRef = useRef<HTMLInputElement | null>(null)
  const [selectedFile, setSelectedFile] = useState<File | null>(null)
  const [title, setTitle] = useState("")
  const [targetCollectionId, setTargetCollectionId] = useState(
    selectedCollectionId || DEFAULT_COLLECTION_OPTION,
  )
  const [isDragOver, setIsDragOver] = useState(false)
  const [fileError, setFileError] = useState("")
  const [deleteTarget, setDeleteTarget] = useState<KnowledgeDocument | null>(
    null,
  )

  useEffect(() => {
    setTargetCollectionId(selectedCollectionId || DEFAULT_COLLECTION_OPTION)
  }, [selectedCollectionId])

  const effectiveMaxMB =
    maxFileSizeMB > 0 ? maxFileSizeMB : DEFAULT_MAX_FILE_SIZE_MB
  const hasEmbeddingModel = embeddingModel.trim().length > 0

  const collectionMap = new Map(collections.map((col) => [col.id, col]))

  const pickFile = (file: File | null) => {
    if (!file) {
      setSelectedFile(null)
      setFileError("")
      return
    }
    const result = validateKnowledgeFile(file, effectiveMaxMB)
    if (!result.ok) {
      setSelectedFile(null)
      if (result.code === "unsupported_extension") {
        setFileError(
          t("knowledge.documents.error_unsupported_type", {
            ext: result.extension || file.name,
          }),
        )
      } else if (result.code === "empty_file") {
        setFileError(t("knowledge.documents.error_empty_file"))
      } else {
        setFileError(
          t("knowledge.documents.error_file_too_large", {
            maxMB: effectiveMaxMB,
          }),
        )
      }
      return
    }
    setFileError("")
    setSelectedFile(file)
  }

  const handleDrop = (event: React.DragEvent<HTMLDivElement>) => {
    event.preventDefault()
    setIsDragOver(false)
    const dropped = event.dataTransfer.files?.[0] ?? null
    pickFile(dropped)
  }

  const handleUploadSubmit = async (
    event: React.FormEvent<HTMLFormElement>,
  ) => {
    event.preventDefault()
    if (!selectedFile) {
      setFileError(t("knowledge.documents.error_file_required"))
      return
    }
    const validation = validateKnowledgeFile(selectedFile, effectiveMaxMB)
    if (!validation.ok) {
      pickFile(selectedFile)
      return
    }
    setFileError("")
    const ok = await onUploadDocument({
      file: selectedFile,
      filename: selectedFile.name,
      collection_id:
        targetCollectionId !== DEFAULT_COLLECTION_OPTION
          ? targetCollectionId
          : undefined,
      title: title.trim() || undefined,
    })
    if (ok) {
      setSelectedFile(null)
      setTitle("")
      if (fileInputRef.current) {
        fileInputRef.current.value = ""
      }
    }
  }

  const handleConfirmDelete = async () => {
    if (!deleteTarget) return
    await onDeleteDocument(deleteTarget.id)
    setDeleteTarget(null)
  }

  return (
    <>
      <Card size="sm">
        <CardHeader>
          <CardTitle>{t("knowledge.documents.title")}</CardTitle>
          <CardDescription>
            {t("knowledge.documents.description", {
              maxMB: effectiveMaxMB,
              formats: SUPPORTED_KNOWLEDGE_EXTENSIONS.join(", "),
            })}
          </CardDescription>
          <CardAction>
            <div className="flex flex-col items-end gap-1">
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={!hasEmbeddingModel || isBackfilling}
                onClick={() => {
                  void onBackfillEmbeddings()
                }}
              >
                <IconRefresh
                  className={`size-4 ${isBackfilling ? "animate-spin" : ""}`}
                />
                {isBackfilling
                  ? t("knowledge.documents.backfilling")
                  : t("knowledge.documents.backfill")}
              </Button>
              {!hasEmbeddingModel && (
                <span className="text-muted-foreground max-w-56 text-right text-[11px]">
                  {t("knowledge.documents.backfill_disabled_hint")}
                </span>
              )}
            </div>
          </CardAction>
        </CardHeader>

        <CardContent className="flex flex-col gap-5">
          <form
            onSubmit={handleUploadSubmit}
            className="bg-muted/20 flex flex-col gap-4 rounded-xl border p-4"
          >
            <div
              onDragOver={(event) => {
                event.preventDefault()
                setIsDragOver(true)
              }}
              onDragLeave={() => setIsDragOver(false)}
              onDrop={handleDrop}
              className={cn(
                "flex flex-col items-center justify-center gap-2 rounded-lg border border-dashed px-4 py-6 text-center transition-colors",
                isDragOver
                  ? "border-primary bg-primary/5"
                  : "border-border hover:border-primary/50",
              )}
            >
              <IconUpload className="text-muted-foreground size-6" />
              <p className="text-sm font-medium">
                {selectedFile
                  ? `${selectedFile.name} (${formatBytes(selectedFile.size)})`
                  : t("knowledge.documents.drop_hint")}
              </p>
              <p className="text-muted-foreground text-xs">
                {t("knowledge.documents.drop_subhint", {
                  maxMB: effectiveMaxMB,
                })}
              </p>
              <input
                ref={fileInputRef}
                type="file"
                accept={KNOWLEDGE_FILE_ACCEPT}
                className="sr-only"
                id="knowledge-doc-file-input"
                onChange={(event) => pickFile(event.target.files?.[0] ?? null)}
              />
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={isUploading}
                onClick={() => fileInputRef.current?.click()}
              >
                {t("knowledge.documents.choose_file")}
              </Button>
            </div>

            {fileError && (
              <p className="text-destructive text-xs">{fileError}</p>
            )}

            <div className="grid gap-3 sm:grid-cols-2">
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="knowledge-upload-title">
                  {t("knowledge.documents.title_label")}
                </Label>
                <Input
                  id="knowledge-upload-title"
                  value={title}
                  onChange={(event) => setTitle(event.target.value)}
                  placeholder={t("knowledge.documents.title_placeholder")}
                  disabled={isUploading}
                />
              </div>

              <div className="flex flex-col gap-1.5">
                <Label htmlFor="knowledge-upload-collection">
                  {t("knowledge.documents.collection_label")}
                </Label>
                <Select
                  value={targetCollectionId}
                  onValueChange={setTargetCollectionId}
                  disabled={isUploading}
                >
                  <SelectTrigger
                    id="knowledge-upload-collection"
                    className="w-full"
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value={DEFAULT_COLLECTION_OPTION}>
                      {t("knowledge.documents.default_collection")}
                    </SelectItem>
                    {collections.map((collection) => (
                      <SelectItem key={collection.id} value={collection.id}>
                        {collection.name}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            </div>

            <div className="flex justify-end">
              <Button type="submit" disabled={isUploading || !selectedFile}>
                <IconUpload className="size-4" />
                {isUploading
                  ? t("knowledge.documents.uploading")
                  : t("knowledge.documents.upload")}
              </Button>
            </div>
          </form>

          {isLoading ? (
            <p className="text-muted-foreground py-6 text-center text-sm">
              {t("labels.loading")}
            </p>
          ) : documents.length === 0 ? (
            <p className="text-muted-foreground rounded-lg border border-dashed px-4 py-8 text-center text-sm">
              {t("knowledge.documents.empty")}
            </p>
          ) : (
            <div className="overflow-x-auto rounded-lg border">
              <table className="w-full text-left text-sm">
                <thead className="bg-muted/40 text-muted-foreground border-b text-xs">
                  <tr>
                    <th className="px-3 py-2 font-medium">
                      {t("knowledge.documents.col_title")}
                    </th>
                    <th className="px-3 py-2 font-medium">
                      {t("knowledge.documents.col_type")}
                    </th>
                    <th className="px-3 py-2 font-medium">
                      {t("knowledge.documents.col_size")}
                    </th>
                    <th className="px-3 py-2 font-medium">
                      {t("knowledge.documents.col_chunks")}
                    </th>
                    <th className="px-3 py-2 font-medium">
                      {t("knowledge.documents.col_status")}
                    </th>
                    <th className="px-3 py-2 font-medium">
                      {t("knowledge.documents.col_updated")}
                    </th>
                    <th className="px-3 py-2 text-right font-medium">
                      {t("knowledge.documents.col_actions")}
                    </th>
                  </tr>
                </thead>
                <tbody className="divide-y">
                  {documents.map((doc) => {
                    const col = collectionMap.get(doc.collection_id)
                    return (
                      <tr key={doc.id} className="hover:bg-muted/30">
                        <td className="max-w-xs px-3 py-2.5">
                          <div className="text-foreground truncate font-medium">
                            {doc.title || doc.source_path}
                          </div>
                          <div className="text-muted-foreground flex flex-wrap items-center gap-1.5 text-xs">
                            <span className="truncate font-mono">
                              {doc.source_path}
                            </span>
                            {col && (
                              <Badge variant="outline" className="h-4 px-1.5">
                                {col.name}
                              </Badge>
                            )}
                          </div>
                          {doc.error_msg && (
                            <p className="text-destructive mt-1 text-xs break-all">
                              {doc.error_msg}
                            </p>
                          )}
                        </td>
                        <td className="text-muted-foreground px-3 py-2.5 font-mono text-xs whitespace-nowrap">
                          {doc.source_type || doc.mime_type || "-"}
                        </td>
                        <td className="text-muted-foreground px-3 py-2.5 text-xs whitespace-nowrap">
                          {formatBytes(doc.size_bytes)}
                        </td>
                        <td className="text-muted-foreground px-3 py-2.5 text-xs whitespace-nowrap">
                          {doc.chunk_count}
                        </td>
                        <td className="px-3 py-2.5 whitespace-nowrap">
                          <Badge
                            variant={
                              doc.status === "ready" || doc.status === "indexed"
                                ? "default"
                                : doc.status === "failed" ||
                                    doc.status === "error"
                                  ? "destructive"
                                  : "secondary"
                            }
                          >
                            {doc.status}
                          </Badge>
                        </td>
                        <td className="text-muted-foreground px-3 py-2.5 text-xs whitespace-nowrap">
                          {doc.updated_at}
                        </td>
                        <td className="px-3 py-2.5 text-right whitespace-nowrap">
                          <Button
                            type="button"
                            variant="ghost"
                            size="icon-sm"
                            disabled={isDeleting}
                            aria-label={t("knowledge.documents.delete_aria", {
                              title: doc.title || doc.source_path,
                            })}
                            onClick={() => setDeleteTarget(doc)}
                            className="text-muted-foreground hover:text-destructive"
                          >
                            <IconTrash className="size-4" />
                          </Button>
                        </td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>
          )}
        </CardContent>
      </Card>

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        title={t("knowledge.documents.delete_title")}
        description={t("knowledge.documents.delete_description", {
          title: deleteTarget?.title || deleteTarget?.source_path || "",
        })}
        confirmLabel={t("common.delete")}
        cancelLabel={t("common.cancel")}
        confirmVariant="destructive"
        busy={isDeleting}
        onConfirm={() => {
          void handleConfirmDelete()
        }}
      />
    </>
  )
}
