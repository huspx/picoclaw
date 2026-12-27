import {
  IconArrowDown,
  IconArrowUp,
  IconCopy,
  IconDeviceFloppy,
  IconPlus,
  IconStar,
  IconTrash,
} from "@tabler/icons-react"
import { useQuery, useQueryClient } from "@tanstack/react-query"
import { useEffect, useMemo, useState } from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"

import {
  type AgentRefSummary,
  getAgentsConfig,
  updateAgentsConfig,
} from "@/api/agents"
import { getModels } from "@/api/models"
import { getSkills } from "@/api/skills"
import {
  type AgentFormRow,
  type DispatchRuleFormRow,
  type MentionedFilter,
  type SubagentAllowMode,
  agentsResponseToDraft,
  draftToUpdatePayload,
  normalizeAgentId,
  validateAgentsDraft,
} from "@/components/agent/agents/agents-model"
import { ConfigChangeNotice } from "@/components/config-change-notice"
import { PageHeader } from "@/components/page-header"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Textarea } from "@/components/ui/textarea"
import { showSaveSuccessOrRestartToast } from "@/lib/restart-required"
import { refreshGatewayState } from "@/store/gateway"

type AgentsTab = "agents" | "dispatch"

function makeNewAgentRow(id = "", isDefault = false): AgentFormRow {
  return {
    uid: `agent-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`,
    id,
    default: isDefault,
    name: "",
    workspace: "",
    modelPrimary: "",
    modelFallbacksText: "",
    skills: [],
    customSkillInput: "",
    subagentMode: "none",
    subagentAllowAgents: [],
    subagentModelPrimary: "",
    subagentModelFallbacksText: "",
  }
}

function makeNewRuleRow(agent = ""): DispatchRuleFormRow {
  return {
    uid: `rule-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`,
    name: "",
    agent,
    channel: "",
    account: "",
    space: "",
    chat: "",
    topic: "",
    sender: "",
    mentioned: "any",
    sessionDimensionsText: "",
  }
}

export function AgentsPage() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()

  const { data, isLoading, error } = useQuery({
    queryKey: ["agents"],
    queryFn: getAgentsConfig,
  })
  const { data: modelsData } = useQuery({
    queryKey: ["models"],
    queryFn: getModels,
    staleTime: 60 * 1000,
  })
  const { data: skillsData } = useQuery({
    queryKey: ["skills"],
    queryFn: getSkills,
    staleTime: 60 * 1000,
  })

  const [tab, setTab] = useState<AgentsTab>("agents")
  const [agents, setAgents] = useState<AgentFormRow[]>([])
  const [rules, setRules] = useState<DispatchRuleFormRow[]>([])
  const [baselineKey, setBaselineKey] = useState("")
  const [selectedUID, setSelectedUID] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    if (!data) return
    const draft = agentsResponseToDraft(data)
    setAgents(draft.agents)
    setRules(draft.rules)
    setBaselineKey(
      JSON.stringify(draftToUpdatePayload(draft.agents, draft.rules)),
    )
    setSelectedUID((prev) =>
      prev && draft.agents.some((a) => a.uid === prev)
        ? prev
        : (draft.agents[0]?.uid ?? null),
    )
  }, [data])

  const references: Record<string, AgentRefSummary> = useMemo(
    () => data?.references ?? {},
    [data],
  )

  const modelNames = useMemo(
    () =>
      Array.from(
        new Set(
          (modelsData?.models ?? [])
            .map((m) => m.model_name?.trim())
            .filter((name): name is string => Boolean(name)),
        ),
      ),
    [modelsData],
  )

  const availableSkills = useMemo(
    () =>
      Array.from(
        new Set(
          (skillsData?.skills ?? [])
            .map((s) => s.name?.trim())
            .filter((name): name is string => Boolean(name)),
        ),
      ).sort(),
    [skillsData],
  )

  const currentPayload = useMemo(
    () => draftToUpdatePayload(agents, rules),
    [agents, rules],
  )
  const isDirty =
    baselineKey !== "" && JSON.stringify(currentPayload) !== baselineKey

  const selectedAgent =
    agents.find((a) => a.uid === selectedUID) ?? agents[0] ?? null

  const updateAgent = <K extends keyof AgentFormRow>(
    uid: string,
    key: K,
    value: AgentFormRow[K],
  ) => {
    setAgents((prev) =>
      prev.map((row) => (row.uid === uid ? { ...row, [key]: value } : row)),
    )
  }

  const setDefaultAgent = (uid: string) => {
    setAgents((prev) =>
      prev.map((row) => ({ ...row, default: row.uid === uid })),
    )
  }

  const handleInitMain = () => {
    const mainRow = makeNewAgentRow("main", true)
    mainRow.name = "Main"
    setAgents([mainRow])
    setSelectedUID(mainRow.uid)
  }

  const handleAddAgent = () => {
    const nextIdx = agents.length + 1
    const row = makeNewAgentRow(`agent-${nextIdx}`, agents.length === 0)
    setAgents((prev) => [...prev, row])
    setSelectedUID(row.uid)
  }

  const handleCloneAgent = (source: AgentFormRow) => {
    const cloned: AgentFormRow = {
      ...source,
      uid: `agent-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`,
      id: `${source.id || "agent"}-copy`,
      default: false,
      skills: [...source.skills],
      subagentAllowAgents: [...source.subagentAllowAgents],
    }
    setAgents((prev) => [...prev, cloned])
    setSelectedUID(cloned.uid)
  }

  const handleRemoveAgent = (row: AgentFormRow) => {
    const norm = normalizeAgentId(row.id)
    const refChannels = references[norm]?.channels ?? []
    if (refChannels.length > 0) {
      toast.error(
        t("pages.agents.delete_blocked_channels", {
          id: norm,
          channels: refChannels.join(", "),
        }),
      )
      return
    }
    setAgents((prev) => {
      const next = prev.filter((item) => item.uid !== row.uid)
      if (selectedUID === row.uid) {
        setSelectedUID(next[0]?.uid ?? null)
      }
      return next
    })
  }

  const updateRule = <K extends keyof DispatchRuleFormRow>(
    uid: string,
    key: K,
    value: DispatchRuleFormRow[K],
  ) => {
    setRules((prev) =>
      prev.map((row) => (row.uid === uid ? { ...row, [key]: value } : row)),
    )
  }

  const moveRule = (index: number, delta: -1 | 1) => {
    setRules((prev) => {
      const target = index + delta
      if (target < 0 || target >= prev.length) return prev
      const copy = [...prev]
      const [item] = copy.splice(index, 1)
      copy.splice(target, 0, item)
      return copy
    })
  }

  const handleReset = () => {
    if (!data) return
    const draft = agentsResponseToDraft(data)
    setAgents(draft.agents)
    setRules(draft.rules)
    setSelectedUID(draft.agents[0]?.uid ?? null)
  }

  const handleSave = async () => {
    const errors = validateAgentsDraft(agents, rules, references)
    if (errors.length > 0) {
      toast.error(errors[0])
      return
    }
    setSaving(true)
    try {
      const saved = await updateAgentsConfig(currentPayload)
      const draft = agentsResponseToDraft(saved)
      setAgents(draft.agents)
      setRules(draft.rules)
      setBaselineKey(
        JSON.stringify(draftToUpdatePayload(draft.agents, draft.rules)),
      )
      await queryClient.invalidateQueries({ queryKey: ["agents"] })
      await queryClient.invalidateQueries({ queryKey: ["channels"] })
      await queryClient.invalidateQueries({ queryKey: ["config"] })
      const gateway = await refreshGatewayState({ force: true })
      showSaveSuccessOrRestartToast(
        t,
        t("pages.agents.save_success"),
        t("navigation.agents"),
        gateway?.restartRequired === true,
      )
    } catch (err) {
      toast.error(
        err instanceof Error ? err.message : t("pages.agents.save_error"),
      )
    } finally {
      setSaving(false)
    }
  }

  const agentIDOptions =
    agents.length > 0
      ? agents.map((a) => normalizeAgentId(a.id)).filter(Boolean)
      : ["main"]

  return (
    <div className="flex h-full min-h-0 flex-col">
      <PageHeader title={t("pages.agents.title")}>
        <Button
          variant="outline"
          size="sm"
          onClick={
            tab === "agents"
              ? handleAddAgent
              : () =>
                  setRules((prev) => [
                    ...prev,
                    makeNewRuleRow(agentIDOptions[0] ?? "main"),
                  ])
          }
        >
          <IconPlus className="size-4" />
          {tab === "agents"
            ? t("pages.agents.add_agent")
            : t("pages.agents.add_rule")}
        </Button>
      </PageHeader>

      <div className="min-h-0 flex-1 overflow-y-auto p-4 sm:p-6">
        <div className="mx-auto flex w-full max-w-6xl flex-col gap-4">
          <p className="text-muted-foreground text-sm">
            {t("pages.agents.description")}
          </p>

          <div className="flex flex-wrap gap-2 border-b pb-3">
            <button
              type="button"
              onClick={() => setTab("agents")}
              className={`rounded-md px-3 py-1.5 text-sm transition-colors ${
                tab === "agents"
                  ? "bg-primary text-primary-foreground"
                  : "hover:bg-muted"
              }`}
            >
              {t("pages.agents.tab_list")} ({agents.length})
            </button>
            <button
              type="button"
              onClick={() => setTab("dispatch")}
              className={`rounded-md px-3 py-1.5 text-sm transition-colors ${
                tab === "dispatch"
                  ? "bg-primary text-primary-foreground"
                  : "hover:bg-muted"
              }`}
            >
              {t("pages.agents.tab_dispatch")} ({rules.length})
            </button>
          </div>

          {isLoading ? (
            <p className="text-muted-foreground text-sm">
              {t("labels.loading")}
            </p>
          ) : error ? (
            <p className="text-destructive text-sm">
              {t("pages.agents.load_error")}
            </p>
          ) : tab === "agents" ? (
            agents.length === 0 ? (
              <div className="flex flex-col items-start gap-3 rounded-lg border p-6 text-sm">
                <div className="font-medium">
                  {t("pages.agents.implicit_main_title")}
                </div>
                <p className="text-muted-foreground">
                  {t("pages.agents.implicit_main_desc")}
                </p>
                <Button onClick={handleInitMain}>
                  <IconPlus className="size-4" />
                  {t("pages.agents.enable_multi_agent")}
                </Button>
              </div>
            ) : (
              <div className="grid gap-4 lg:grid-cols-[280px_1fr]">
                <div className="flex flex-col gap-2">
                  {agents.map((row) => {
                    const norm = normalizeAgentId(row.id)
                    const ref = references[norm]
                    const isSelected = selectedAgent?.uid === row.uid
                    return (
                      <div
                        key={row.uid}
                        onClick={() => setSelectedUID(row.uid)}
                        className={`cursor-pointer rounded-lg border p-3 text-sm transition-colors ${
                          isSelected
                            ? "border-primary bg-primary/5"
                            : "hover:bg-muted/50"
                        }`}
                      >
                        <div className="flex items-center justify-between gap-2">
                          <span className="truncate font-medium">
                            {row.name || row.id || t("pages.agents.unnamed")}
                          </span>
                          {row.default && (
                            <Badge variant="secondary" className="text-[10px]">
                              {t("pages.agents.default_badge")}
                            </Badge>
                          )}
                        </div>
                        <div className="text-muted-foreground mt-1 truncate font-mono text-xs">
                          {norm}
                        </div>
                        {ref &&
                          (ref.channels.length > 0 ||
                            ref.dispatch_rules.length > 0) && (
                            <div className="text-muted-foreground mt-1.5 flex flex-wrap gap-1 text-[10px]">
                              {ref.channels.map((ch) => (
                                <span
                                  key={ch}
                                  className="rounded border px-1.5 py-0.5"
                                >
                                  #{ch}
                                </span>
                              ))}
                              {ref.dispatch_rules.map((rn) => (
                                <span
                                  key={rn}
                                  className="rounded border px-1.5 py-0.5"
                                >
                                  ↳ {rn}
                                </span>
                              ))}
                            </div>
                          )}
                      </div>
                    )
                  })}
                </div>

                {selectedAgent && (
                  <div className="flex flex-col gap-4 rounded-lg border p-4 text-sm">
                    <div className="flex flex-wrap items-center justify-between gap-2 border-b pb-3">
                      <div>
                        <div className="font-semibold">
                          {selectedAgent.name ||
                            selectedAgent.id ||
                            t("pages.agents.unnamed")}
                        </div>
                        <div className="text-muted-foreground font-mono text-xs">
                          {t("pages.agents.normalized_id")}:{" "}
                          {normalizeAgentId(selectedAgent.id)}
                        </div>
                      </div>
                      <div className="flex flex-wrap gap-2">
                        <Button
                          variant={
                            selectedAgent.default ? "secondary" : "outline"
                          }
                          size="sm"
                          disabled={selectedAgent.default}
                          onClick={() => setDefaultAgent(selectedAgent.uid)}
                        >
                          <IconStar className="size-4" />
                          {t("pages.agents.set_default")}
                        </Button>
                        <Button
                          variant="outline"
                          size="sm"
                          onClick={() => handleCloneAgent(selectedAgent)}
                        >
                          <IconCopy className="size-4" />
                          {t("pages.agents.clone")}
                        </Button>
                        <Button
                          variant="outline"
                          size="sm"
                          onClick={() => handleRemoveAgent(selectedAgent)}
                        >
                          <IconTrash className="size-4" />
                          {t("pages.agents.delete")}
                        </Button>
                      </div>
                    </div>

                    <div className="grid gap-3 sm:grid-cols-2">
                      <label className="flex flex-col gap-1">
                        <span className="font-medium">
                          {t("pages.agents.field_id")}
                        </span>
                        <Input
                          value={selectedAgent.id}
                          onChange={(e) =>
                            updateAgent(selectedAgent.uid, "id", e.target.value)
                          }
                          placeholder="support-bot"
                        />
                      </label>
                      <label className="flex flex-col gap-1">
                        <span className="font-medium">
                          {t("pages.agents.field_name")}
                        </span>
                        <Input
                          value={selectedAgent.name}
                          onChange={(e) =>
                            updateAgent(
                              selectedAgent.uid,
                              "name",
                              e.target.value,
                            )
                          }
                          placeholder="Support Bot"
                        />
                      </label>
                    </div>

                    <label className="flex flex-col gap-1">
                      <span className="font-medium">
                        {t("pages.agents.field_workspace")}
                      </span>
                      <Input
                        value={selectedAgent.workspace}
                        onChange={(e) =>
                          updateAgent(
                            selectedAgent.uid,
                            "workspace",
                            e.target.value,
                          )
                        }
                        placeholder={
                          data?.defaults.workspace || "~/.picoclaw/workspace"
                        }
                      />
                      <span className="text-muted-foreground text-xs">
                        {t("pages.agents.field_workspace_hint")}
                      </span>
                    </label>

                    <div className="grid gap-3 sm:grid-cols-2">
                      <label className="flex flex-col gap-1">
                        <span className="font-medium">
                          {t("pages.agents.field_model_primary")}
                        </span>
                        <Input
                          list="agents-model-options"
                          value={selectedAgent.modelPrimary}
                          onChange={(e) =>
                            updateAgent(
                              selectedAgent.uid,
                              "modelPrimary",
                              e.target.value,
                            )
                          }
                          placeholder={data?.defaults.model_name || ""}
                        />
                      </label>
                      <label className="flex flex-col gap-1">
                        <span className="font-medium">
                          {t("pages.agents.field_model_fallbacks")}
                        </span>
                        <Textarea
                          className="min-h-16 font-mono text-xs"
                          value={selectedAgent.modelFallbacksText}
                          onChange={(e) =>
                            updateAgent(
                              selectedAgent.uid,
                              "modelFallbacksText",
                              e.target.value,
                            )
                          }
                          placeholder={t(
                            "pages.agents.field_model_fallbacks_hint",
                          )}
                        />
                      </label>
                    </div>

                    <div className="flex flex-col gap-2 rounded-md border p-3">
                      <div className="font-medium">
                        {t("pages.agents.field_skills")}
                      </div>
                      <p className="text-muted-foreground text-xs">
                        {t("pages.agents.field_skills_hint")}
                      </p>
                      {availableSkills.length > 0 && (
                        <div className="flex flex-wrap gap-1.5">
                          {availableSkills.map((skill) => {
                            const active = selectedAgent.skills.includes(skill)
                            return (
                              <button
                                key={skill}
                                type="button"
                                onClick={() =>
                                  updateAgent(
                                    selectedAgent.uid,
                                    "skills",
                                    active
                                      ? selectedAgent.skills.filter(
                                          (s) => s !== skill,
                                        )
                                      : [...selectedAgent.skills, skill],
                                  )
                                }
                                className={`rounded border px-2 py-0.5 text-xs transition-colors ${
                                  active
                                    ? "border-primary bg-primary text-primary-foreground"
                                    : "hover:bg-muted"
                                }`}
                              >
                                {skill}
                              </button>
                            )
                          })}
                        </div>
                      )}
                      <div className="flex gap-2">
                        <Input
                          value={selectedAgent.customSkillInput}
                          onChange={(e) =>
                            updateAgent(
                              selectedAgent.uid,
                              "customSkillInput",
                              e.target.value,
                            )
                          }
                          placeholder={t(
                            "pages.agents.custom_skill_placeholder",
                          )}
                          className="h-8 text-xs"
                        />
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          onClick={() => {
                            const name = selectedAgent.customSkillInput.trim()
                            if (!name) return
                            if (!selectedAgent.skills.includes(name)) {
                              updateAgent(selectedAgent.uid, "skills", [
                                ...selectedAgent.skills,
                                name,
                              ])
                            }
                            updateAgent(
                              selectedAgent.uid,
                              "customSkillInput",
                              "",
                            )
                          }}
                        >
                          {t("pages.agents.add_skill")}
                        </Button>
                      </div>
                    </div>

                    <div className="flex flex-col gap-3 rounded-md border p-3">
                      <div className="font-medium">
                        {t("pages.agents.field_subagents")}
                      </div>
                      <Select
                        value={selectedAgent.subagentMode}
                        onValueChange={(value) =>
                          updateAgent(
                            selectedAgent.uid,
                            "subagentMode",
                            value as SubagentAllowMode,
                          )
                        }
                      >
                        <SelectTrigger className="w-full sm:w-64">
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectItem value="none">
                            {t("pages.agents.subagent_mode_none")}
                          </SelectItem>
                          <SelectItem value="all">
                            {t("pages.agents.subagent_mode_all")}
                          </SelectItem>
                          <SelectItem value="selected">
                            {t("pages.agents.subagent_mode_selected")}
                          </SelectItem>
                        </SelectContent>
                      </Select>

                      {selectedAgent.subagentMode === "selected" && (
                        <div className="flex flex-wrap gap-1.5">
                          {agentIDOptions.map((targetId) => {
                            const checked =
                              selectedAgent.subagentAllowAgents.includes(
                                targetId,
                              )
                            return (
                              <button
                                key={targetId}
                                type="button"
                                onClick={() =>
                                  updateAgent(
                                    selectedAgent.uid,
                                    "subagentAllowAgents",
                                    checked
                                      ? selectedAgent.subagentAllowAgents.filter(
                                          (a) => a !== targetId,
                                        )
                                      : [
                                          ...selectedAgent.subagentAllowAgents,
                                          targetId,
                                        ],
                                  )
                                }
                                className={`rounded border px-2 py-0.5 font-mono text-xs ${
                                  checked
                                    ? "border-primary bg-primary text-primary-foreground"
                                    : "hover:bg-muted"
                                }`}
                              >
                                {targetId}
                              </button>
                            )
                          })}
                        </div>
                      )}

                      <div className="grid gap-3 sm:grid-cols-2">
                        <label className="flex flex-col gap-1 text-xs">
                          <span className="text-muted-foreground">
                            {t("pages.agents.subagent_model_primary")}
                          </span>
                          <Input
                            list="agents-model-options"
                            value={selectedAgent.subagentModelPrimary}
                            onChange={(e) =>
                              updateAgent(
                                selectedAgent.uid,
                                "subagentModelPrimary",
                                e.target.value,
                              )
                            }
                            className="h-8 text-xs"
                          />
                        </label>
                        <label className="flex flex-col gap-1 text-xs">
                          <span className="text-muted-foreground">
                            {t("pages.agents.subagent_model_fallbacks")}
                          </span>
                          <Input
                            value={selectedAgent.subagentModelFallbacksText}
                            onChange={(e) =>
                              updateAgent(
                                selectedAgent.uid,
                                "subagentModelFallbacksText",
                                e.target.value,
                              )
                            }
                            className="h-8 font-mono text-xs"
                            placeholder="model-a, model-b"
                          />
                        </label>
                      </div>
                    </div>
                  </div>
                )}
              </div>
            )
          ) : (
            <div className="flex flex-col gap-3">
              <p className="text-muted-foreground text-xs">
                {t("pages.agents.dispatch_hint")}
              </p>
              {rules.length === 0 ? (
                <div className="text-muted-foreground rounded-lg border p-6 text-center text-sm">
                  {t("pages.agents.no_rules")}
                </div>
              ) : (
                rules.map((rule, index) => (
                  <div
                    key={rule.uid}
                    className="flex flex-col gap-3 rounded-lg border p-4 text-sm"
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="font-medium">
                        #{index + 1} {rule.name || t("pages.agents.rule_label")}
                      </span>
                      <div className="flex gap-1.5">
                        <Button
                          variant="outline"
                          size="sm"
                          disabled={index === 0}
                          onClick={() => moveRule(index, -1)}
                        >
                          <IconArrowUp className="size-4" />
                        </Button>
                        <Button
                          variant="outline"
                          size="sm"
                          disabled={index === rules.length - 1}
                          onClick={() => moveRule(index, 1)}
                        >
                          <IconArrowDown className="size-4" />
                        </Button>
                        <Button
                          variant="outline"
                          size="sm"
                          onClick={() =>
                            setRules((prev) =>
                              prev.filter((item) => item.uid !== rule.uid),
                            )
                          }
                        >
                          <IconTrash className="size-4" />
                        </Button>
                      </div>
                    </div>

                    <div className="grid gap-2 sm:grid-cols-3">
                      <label className="flex flex-col gap-1 text-xs">
                        <span className="text-muted-foreground">
                          {t("pages.agents.rule_name")}
                        </span>
                        <Input
                          value={rule.name}
                          onChange={(e) =>
                            updateRule(rule.uid, "name", e.target.value)
                          }
                          className="h-8 text-xs"
                        />
                      </label>
                      <label className="flex flex-col gap-1 text-xs">
                        <span className="text-muted-foreground">
                          {t("pages.agents.rule_target_agent")}
                        </span>
                        <select
                          className="border-input bg-background h-8 rounded-md border px-2 text-xs"
                          value={rule.agent}
                          onChange={(e) =>
                            updateRule(rule.uid, "agent", e.target.value)
                          }
                        >
                          <option value="">-</option>
                          {agentIDOptions.map((id) => (
                            <option key={id} value={id}>
                              {id}
                            </option>
                          ))}
                        </select>
                      </label>
                      <label className="flex flex-col gap-1 text-xs">
                        <span className="text-muted-foreground">
                          {t("pages.agents.rule_mentioned")}
                        </span>
                        <select
                          className="border-input bg-background h-8 rounded-md border px-2 text-xs"
                          value={rule.mentioned}
                          onChange={(e) =>
                            updateRule(
                              rule.uid,
                              "mentioned",
                              e.target.value as MentionedFilter,
                            )
                          }
                        >
                          <option value="any">
                            {t("pages.agents.rule_mentioned_any")}
                          </option>
                          <option value="true">
                            {t("pages.agents.rule_mentioned_true")}
                          </option>
                          <option value="false">
                            {t("pages.agents.rule_mentioned_false")}
                          </option>
                        </select>
                      </label>
                    </div>

                    <div className="grid gap-2 sm:grid-cols-3 lg:grid-cols-6">
                      {(
                        [
                          ["channel", "channel"],
                          ["account", "account"],
                          ["space", "space"],
                          ["chat", "chat"],
                          ["topic", "topic"],
                          ["sender", "sender"],
                        ] as const
                      ).map(([field, label]) => (
                        <label
                          key={field}
                          className="flex flex-col gap-1 text-xs"
                        >
                          <span className="text-muted-foreground">{label}</span>
                          <Input
                            value={rule[field]}
                            onChange={(e) =>
                              updateRule(rule.uid, field, e.target.value)
                            }
                            className="h-8 font-mono text-xs"
                          />
                        </label>
                      ))}
                    </div>

                    <label className="flex flex-col gap-1 text-xs">
                      <span className="text-muted-foreground">
                        {t("pages.agents.rule_session_dimensions")}
                      </span>
                      <Input
                        value={rule.sessionDimensionsText}
                        onChange={(e) =>
                          updateRule(
                            rule.uid,
                            "sessionDimensionsText",
                            e.target.value,
                          )
                        }
                        placeholder="chat, sender"
                        className="h-8 font-mono text-xs"
                      />
                    </label>
                  </div>
                ))
              )}
            </div>
          )}

          {modelNames.length > 0 && (
            <datalist id="agents-model-options">
              {modelNames.map((name) => (
                <option key={name} value={name} />
              ))}
            </datalist>
          )}
        </div>
      </div>

      {isDirty && (
        <div className="border-border/70 bg-background/95 shrink-0 border-t px-4 py-3 backdrop-blur">
          <div className="mx-auto flex w-full max-w-6xl flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div className="flex-1">
              <ConfigChangeNotice
                kind="save"
                title={t("common.saveChangesTitle")}
                description={t("pages.config.unsaved_changes")}
              />
            </div>
            <div className="flex justify-end gap-2">
              <Button variant="outline" onClick={handleReset} disabled={saving}>
                {t("common.reset")}
              </Button>
              <Button onClick={handleSave} disabled={saving}>
                <IconDeviceFloppy className="size-4" />
                {saving ? t("common.saving") : t("common.save")}
              </Button>
            </div>
          </div>
        </div>
      )}
    </div>
  )
}
