import { IconPlus, IconTrash } from "@tabler/icons-react"
import { useState } from "react"
import { useTranslation } from "react-i18next"

import type {
  CreateKnowledgeCollectionPayload,
  KnowledgeCollection,
  KnowledgeVisibility,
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
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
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

import { validateCollectionName } from "./knowledge-model"

interface KnowledgeCollectionsPanelProps {
  collections: KnowledgeCollection[]
  selectedCollectionId: string
  isCreating: boolean
  isDeleting: boolean
  onSelectCollection: (collectionId: string) => void
  onCreateCollection: (
    payload: CreateKnowledgeCollectionPayload,
  ) => Promise<boolean>
  onDeleteCollection: (id: string) => Promise<void>
}

export function KnowledgeCollectionsPanel({
  collections,
  selectedCollectionId,
  isCreating,
  isDeleting,
  onSelectCollection,
  onCreateCollection,
  onDeleteCollection,
}: KnowledgeCollectionsPanelProps) {
  const { t } = useTranslation()
  const [createOpen, setCreateOpen] = useState(false)
  const [name, setName] = useState("")
  const [visibility, setVisibility] = useState<KnowledgeVisibility>("shared")
  const [formError, setFormError] = useState("")
  const [deleteTarget, setDeleteTarget] = useState<KnowledgeCollection | null>(
    null,
  )

  const totalDocs = collections.reduce((sum, col) => sum + col.doc_count, 0)

  const resetCreateForm = () => {
    setName("")
    setVisibility("shared")
    setFormError("")
  }

  const handleOpenChange = (open: boolean) => {
    if (isCreating) return
    setCreateOpen(open)
    if (!open) {
      resetCreateForm()
    }
  }

  const handleSubmitCreate = async (
    event: React.FormEvent<HTMLFormElement>,
  ) => {
    event.preventDefault()
    const validation = validateCollectionName(name)
    if (!validation.ok) {
      setFormError(
        validation.code === "required"
          ? t("knowledge.collections.error_name_required")
          : t("knowledge.collections.error_name_too_long"),
      )
      return
    }
    setFormError("")
    const ok = await onCreateCollection({
      name: validation.value,
      visibility,
    })
    if (ok) {
      setCreateOpen(false)
      resetCreateForm()
    }
  }

  const handleConfirmDelete = async () => {
    if (!deleteTarget) return
    await onDeleteCollection(deleteTarget.id)
    setDeleteTarget(null)
  }

  return (
    <>
      <Card size="sm" className="h-fit">
        <CardHeader>
          <CardTitle>{t("knowledge.collections.title")}</CardTitle>
          <CardDescription>
            {t("knowledge.collections.description")}
          </CardDescription>
          <CardAction>
            <Button type="button" size="sm" onClick={() => setCreateOpen(true)}>
              <IconPlus className="size-4" />
              {t("knowledge.collections.create")}
            </Button>
          </CardAction>
        </CardHeader>
        <CardContent className="flex flex-col gap-2">
          <button
            type="button"
            onClick={() => onSelectCollection("")}
            className={cn(
              "flex w-full items-center justify-between rounded-lg border px-3 py-2 text-left text-sm transition-colors",
              selectedCollectionId === ""
                ? "border-primary bg-primary/10 text-foreground font-medium"
                : "hover:bg-muted/60 text-muted-foreground border-transparent",
            )}
          >
            <span className="truncate">{t("knowledge.collections.all")}</span>
            <Badge variant="outline">{totalDocs}</Badge>
          </button>

          {collections.length === 0 ? (
            <p className="text-muted-foreground rounded-lg border border-dashed px-3 py-6 text-center text-xs">
              {t("knowledge.collections.empty")}
            </p>
          ) : (
            <div className="flex flex-col gap-1.5">
              {collections.map((collection) => {
                const isSelected = selectedCollectionId === collection.id
                return (
                  <div
                    key={collection.id}
                    className={cn(
                      "flex items-center gap-2 rounded-lg border px-3 py-2 transition-colors",
                      isSelected
                        ? "border-primary bg-primary/10"
                        : "border-border/50 hover:bg-muted/50",
                    )}
                  >
                    <button
                      type="button"
                      onClick={() => onSelectCollection(collection.id)}
                      className="flex min-w-0 flex-1 flex-col gap-1 text-left"
                    >
                      <span className="text-foreground truncate text-sm font-medium">
                        {collection.name}
                      </span>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Badge
                          variant={
                            collection.visibility === "private"
                              ? "secondary"
                              : "outline"
                          }
                        >
                          {collection.visibility === "private"
                            ? t("knowledge.visibility.private")
                            : t("knowledge.visibility.shared")}
                        </Badge>
                        <span className="text-muted-foreground text-xs">
                          {t("knowledge.collections.doc_count", {
                            count: collection.doc_count,
                          })}
                        </span>
                      </div>
                    </button>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      disabled={isDeleting}
                      aria-label={t("knowledge.collections.delete_aria", {
                        name: collection.name,
                      })}
                      onClick={() => setDeleteTarget(collection)}
                      className="text-muted-foreground hover:text-destructive shrink-0"
                    >
                      <IconTrash className="size-4" />
                    </Button>
                  </div>
                )
              })}
            </div>
          )}
        </CardContent>
      </Card>

      <Dialog open={createOpen} onOpenChange={handleOpenChange}>
        <DialogContent showCloseButton={!isCreating}>
          <DialogHeader>
            <DialogTitle>{t("knowledge.collections.create_title")}</DialogTitle>
            <DialogDescription>
              {t("knowledge.collections.create_description")}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleSubmitCreate} className="flex flex-col gap-4">
            <div className="flex flex-col gap-2">
              <Label htmlFor="knowledge-collection-name">
                {t("knowledge.collections.name_label")}
              </Label>
              <Input
                id="knowledge-collection-name"
                value={name}
                onChange={(event) => {
                  setName(event.target.value)
                  if (formError) setFormError("")
                }}
                placeholder={t("knowledge.collections.name_placeholder")}
                disabled={isCreating}
                autoFocus
              />
              {formError && (
                <p className="text-destructive text-xs">{formError}</p>
              )}
            </div>

            <div className="flex flex-col gap-2">
              <Label htmlFor="knowledge-collection-visibility">
                {t("knowledge.collections.visibility_label")}
              </Label>
              <Select
                value={visibility}
                onValueChange={(value) =>
                  setVisibility(value as KnowledgeVisibility)
                }
                disabled={isCreating}
              >
                <SelectTrigger
                  id="knowledge-collection-visibility"
                  className="w-full"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="shared">
                    {t("knowledge.visibility.shared_detail")}
                  </SelectItem>
                  <SelectItem value="private">
                    {t("knowledge.visibility.private_detail")}
                  </SelectItem>
                </SelectContent>
              </Select>
              <p className="text-muted-foreground text-xs">
                {t("knowledge.collections.visibility_hint")}
              </p>
            </div>

            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                disabled={isCreating}
                onClick={() => handleOpenChange(false)}
              >
                {t("common.cancel")}
              </Button>
              <Button type="submit" disabled={isCreating}>
                {isCreating
                  ? t("knowledge.collections.creating")
                  : t("knowledge.collections.create_confirm")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        title={t("knowledge.collections.delete_title")}
        description={t("knowledge.collections.delete_description", {
          name: deleteTarget?.name ?? "",
          count: deleteTarget?.doc_count ?? 0,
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
