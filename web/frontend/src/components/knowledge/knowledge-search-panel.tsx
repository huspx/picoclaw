import { IconSearch } from "@tabler/icons-react"
import { useState } from "react"
import { useTranslation } from "react-i18next"

import {
  type KnowledgeCollection,
  type KnowledgeSearchResponse,
  knowledgeApi,
} from "@/api/knowledge"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Switch } from "@/components/ui/switch"

import {
  MAX_KNOWLEDGE_SEARCH_TOP_K,
  buildKnowledgeSearchPayload,
  formatScore,
} from "./knowledge-model"

interface KnowledgeSearchPanelProps {
  collections: KnowledgeCollection[]
  defaultTopK: number
}

export function KnowledgeSearchPanel({
  collections,
  defaultTopK,
}: KnowledgeSearchPanelProps) {
  const { t } = useTranslation()
  const [query, setQuery] = useState("")
  const [collectionId, setCollectionId] = useState("__all__")
  const [topK, setTopK] = useState(String(defaultTopK > 0 ? defaultTopK : 5))
  const [includePrivate, setIncludePrivate] = useState(true)
  const [isSearching, setIsSearching] = useState(false)
  const [error, setError] = useState("")
  const [response, setResponse] = useState<KnowledgeSearchResponse | null>(null)

  const handleSubmit = async (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    const trimmed = query.trim()
    if (!trimmed) {
      setError(t("knowledge.search.error_query_required"))
      return
    }
    const parsedTopK = Number.parseInt(topK, 10)
    const payload = buildKnowledgeSearchPayload({
      query: trimmed,
      collectionId,
      topK: Number.isFinite(parsedTopK) ? parsedTopK : undefined,
      includePrivate,
    })

    setIsSearching(true)
    setError("")
    try {
      const data = await knowledgeApi.search(payload)
      setResponse(data)
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("knowledge.search.error_failed"),
      )
      setResponse(null)
    } finally {
      setIsSearching(false)
    }
  }

  return (
    <Card size="sm">
      <CardHeader>
        <CardTitle>{t("knowledge.search.title")}</CardTitle>
        <CardDescription>{t("knowledge.search.description")}</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <form onSubmit={handleSubmit} className="flex flex-col gap-4">
          <div className="flex flex-col gap-2 sm:flex-row">
            <div className="relative flex-1">
              <IconSearch className="text-muted-foreground absolute top-1/2 left-3 size-4 -translate-y-1/2" />
              <Input
                value={query}
                onChange={(event) => {
                  setQuery(event.target.value)
                  if (error) setError("")
                }}
                placeholder={t("knowledge.search.query_placeholder")}
                className="pl-9"
                disabled={isSearching}
              />
            </div>
            <Button type="submit" disabled={isSearching}>
              <IconSearch className="size-4" />
              {isSearching
                ? t("knowledge.search.searching")
                : t("knowledge.search.submit")}
            </Button>
          </div>

          <div className="grid gap-3 sm:grid-cols-3">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="knowledge-search-collection">
                {t("knowledge.search.collection_label")}
              </Label>
              <Select
                value={collectionId}
                onValueChange={setCollectionId}
                disabled={isSearching}
              >
                <SelectTrigger
                  id="knowledge-search-collection"
                  className="w-full"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="__all__">
                    {t("knowledge.search.all_collections")}
                  </SelectItem>
                  {collections.map((collection) => (
                    <SelectItem key={collection.id} value={collection.id}>
                      {collection.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="knowledge-search-topk">
                {t("knowledge.search.top_k_label")}
              </Label>
              <Input
                id="knowledge-search-topk"
                type="number"
                min={1}
                max={MAX_KNOWLEDGE_SEARCH_TOP_K}
                value={topK}
                onChange={(event) => setTopK(event.target.value)}
                disabled={isSearching}
              />
            </div>

            <div className="flex flex-col justify-end gap-1.5">
              <label className="flex h-8 cursor-pointer items-center justify-between gap-2 rounded-lg border px-3 text-sm">
                <span>{t("knowledge.search.include_private")}</span>
                <Switch
                  checked={includePrivate}
                  onCheckedChange={setIncludePrivate}
                  disabled={isSearching}
                />
              </label>
            </div>
          </div>
        </form>

        {error && (
          <div className="rounded-lg bg-red-500/10 p-3 text-sm text-red-600 dark:text-red-400">
            {error}
          </div>
        )}

        {response && (
          <div className="flex flex-col gap-3 border-t pt-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-muted-foreground text-xs font-medium">
                {t("knowledge.search.result_count", {
                  count: response.results.length,
                })}
              </span>
              <Badge
                variant={response.used_embeddings ? "default" : "secondary"}
              >
                {response.used_embeddings
                  ? t("knowledge.search.mode_hybrid")
                  : t("knowledge.search.mode_lexical")}
              </Badge>
            </div>

            {response.results.length === 0 ? (
              <p className="text-muted-foreground rounded-lg border border-dashed px-4 py-6 text-center text-sm">
                {t("knowledge.search.empty")}
              </p>
            ) : (
              <div className="flex flex-col gap-3">
                {response.results.map((item) => (
                  <div
                    key={item.chunk_id}
                    className="bg-muted/20 flex flex-col gap-2 rounded-lg border p-3"
                  >
                    <div className="flex flex-wrap items-start justify-between gap-2">
                      <div className="min-w-0 flex-1">
                        <p className="text-foreground truncate text-sm font-medium">
                          {item.title || item.source_path}
                        </p>
                        <div className="mt-1 flex flex-wrap items-center gap-1.5">
                          <Badge variant="outline">
                            {item.collection_name}
                          </Badge>
                          <Badge
                            variant={
                              item.visibility === "private"
                                ? "secondary"
                                : "outline"
                            }
                          >
                            {item.visibility === "private"
                              ? t("knowledge.visibility.private")
                              : t("knowledge.visibility.shared")}
                          </Badge>
                          {item.heading && (
                            <span className="text-muted-foreground text-xs">
                              § {item.heading}
                            </span>
                          )}
                        </div>
                      </div>
                      <div className="text-muted-foreground flex flex-wrap items-center gap-2 font-mono text-xs">
                        <span>
                          {t("knowledge.search.score_total", {
                            score: formatScore(item.score),
                          })}
                        </span>
                        <span>
                          {t("knowledge.search.score_lexical", {
                            score: formatScore(item.lexical_score),
                          })}
                        </span>
                        <span>
                          {t("knowledge.search.score_semantic", {
                            score: formatScore(item.semantic_score),
                          })}
                        </span>
                      </div>
                    </div>
                    <p className="text-foreground/90 text-sm whitespace-pre-wrap">
                      {item.snippet}
                    </p>
                  </div>
                ))}
              </div>
            )}
          </div>
        )}
      </CardContent>
    </Card>
  )
}
