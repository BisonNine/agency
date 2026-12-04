/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { IconCode } from "@tabler/icons-react"
import { useQuery, useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { useEffect, useMemo, useRef, useState } from "react"
import { useTranslation } from "react-i18next"

import { HUMAN_AGENTS_QUERY_KEY, patchAppConfig } from "@/api/channels"
import {
  type CoreConfigForm,
  EMPTY_FORM,
  buildFormFromConfig,
  nullableInts,
  parseIntField,
  parseOptionalIntField,
} from "@/components/config/form-model"
import { AgentDefaultsSection } from "@/components/config/sections/agent-defaults-section"
import { AgentModelDefaultsSection } from "@/components/config/sections/agent-model-defaults-section"
import { BackupSection } from "@/components/config/sections/backup-section"
import { ClassifiersSection } from "@/components/config/sections/classifiers-section"
import { ContextManagementSection } from "@/components/config/sections/context-management-section"
import { DevicesSection } from "@/components/config/sections/devices-section"
import { ForumSection } from "@/components/config/sections/forum-section"
import { OperatorSection } from "@/components/config/sections/operator-section"
import { RuntimeSection } from "@/components/config/sections/runtime-section"
import { PageHeader } from "@/components/page-header"
import { Button } from "@/components/ui/button"

type SaveStatus = "saving" | "saved" | "error" | null

// SystemPage is everything about the running system that is not a listener:
// the operator's name, agent defaults, context management, runtime, logging,
// backup, forum maximums, classifier settings and hardware devices. Listeners (ports, HTTPS, allowlists, the
// device gateway) are on the Network page. Fields autosave on a debounce, as
// a JSON merge patch.
export function SystemPage() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { data, isLoading, error } = useQuery({
    queryKey: ["config"],
    queryFn: async () => {
      const res = await fetch("/api/config")
      if (!res.ok) {
        throw new Error("Failed to load config")
      }
      return res.json()
    },
  })

  // The cache may already hold the config on the first render (the page was
  // reached from another page), in which case the "new data" sync below never
  // fires: seed from it. Seeding from the empty form in that case once saved
  // the defaults over the real settings.
  const [form, setForm] = useState<CoreConfigForm>(() =>
    data ? buildFormFromConfig(data) : EMPTY_FORM,
  )
  const [status, setStatus] = useState<SaveStatus>(null)
  // Message for a validation failure (e.g. a bad number), shown inline instead of
  // toast-spamming on every debounced attempt.
  const [saveError, setSaveError] = useState<string | null>(null)

  // Refs so the debounced save reads current values and diffs against the last
  // persisted snapshot (baselineRef) — used to detect a default-agent change,
  // which requires re-sending the whole agents.list (arrays are replaced
  // wholesale by the merge patch, not deep-merged).
  // formRef is written in an effect, not during render: a render-phase ref
  // write is a side effect in render, unsafe under concurrent rendering. The
  // debounce that reads it fires 600 ms later, long after the effect.
  const formRef = useRef<CoreConfigForm>(form)
  // The baseline is state, mirrored into a ref for the debounced save to read
  // at fire time. State rather than a bare ref because it is written from two
  // places — seeding on fetch (during render) and after a successful save — and
  // a render-phase ref write is a side effect in render.
  const [baseline, setBaseline] = useState<CoreConfigForm>(form)
  const baselineRef = useRef<CoreConfigForm>(baseline)
  const saveTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const savedTimer = useRef<ReturnType<typeof setTimeout> | undefined>(
    undefined,
  )

  useEffect(() => {
    formRef.current = form
    baselineRef.current = baseline
  })

  // Seed the form when a fetch lands. Adjusted during render rather than in an
  // effect so the form is never painted empty for a frame, and it fires only
  // when a genuinely new fetch result arrives — never clobbering edits since.
  const [syncedData, setSyncedData] = useState(data)
  if (data && data !== syncedData) {
    setSyncedData(data)
    const parsed = buildFormFromConfig(data)
    setForm(parsed)
    setBaseline(parsed)
  }

  // A link to a field (the Models page links /system#turn-timeout) arrives
  // before the form has loaded, so the router cannot scroll to it; do it
  // once the fields are on the page.
  const loaded = data !== undefined
  useEffect(() => {
    if (!loaded) return
    const id = window.location.hash.slice(1)
    if (id) document.getElementById(id)?.scrollIntoView({ block: "center" })
  }, [loaded])

  // Clear pending timers on unmount so a debounced save can't fire after teardown.
  useEffect(
    () => () => {
      clearTimeout(saveTimer.current)
      clearTimeout(savedTimer.current)
    },
    [],
  )

  // Raw agents.list straight from the loaded config — re-sent verbatim (with the
  // default flag flipped) when the default agent changes, so no agent fields are
  // lost. The backend patch replaces the list array wholesale, so it must be
  // complete.
  const rawAgentList = useMemo<Array<Record<string, unknown>>>(() => {
    const agents = (data as { agents?: { list?: unknown } } | undefined)?.agents
    return Array.isArray(agents?.list)
      ? (agents.list as Array<Record<string, unknown>>)
      : []
  }, [data])

  const agentOptions = useMemo(
    () =>
      rawAgentList
        .filter((a) => a.enabled !== false)
        .map((a) => ({
          id: String(a.id ?? ""),
          name: a.name ? String(a.name) : undefined,
        }))
        .filter((a) => a.id)
        .sort((a, b) => (a.name || a.id).localeCompare(b.name || b.id)),
    [rawAgentList],
  )

  const updateField = <K extends keyof CoreConfigForm>(
    key: K,
    value: CoreConfigForm[K],
  ) => {
    setForm((prev) => ({ ...prev, [key]: value }))
    scheduleSave()
  }

  const scheduleSave = () => {
    clearTimeout(saveTimer.current)
    saveTimer.current = setTimeout(() => void doSave(), 600)
  }

  // doSave validates the current form and, if valid, sends one JSON merge patch.
  // A validation failure (e.g. a non-numeric field) surfaces inline via saveError
  // and skips the patch — no toast spam while the user is mid-edit. It does not
  // refetch config, so edits made during the save are preserved.
  const doSave = async () => {
    const form = formRef.current
    let patch: Record<string, unknown>
    try {
      {
        // base_dir may be blank — the backend then defaults to <data_dir>/agents.
        const baseDir = form.baseDir.trim()
        const maxTokens = parseIntField(form.maxTokens, "Max tokens", {
          min: 1,
        })
        const maxToolIterations = parseIntField(
          form.maxToolIterations,
          "Max tool iterations",
          { min: 1 },
        )
        const requestTimeout = parseIntField(
          form.requestTimeout,
          "Request timeout (s)",
          { min: 0 },
        )
        const turnTimeout = parseIntField(
          form.turnTimeout,
          "Turn timeout (s)",
          { min: 0 },
        )
        const maxSubagentDepth = parseIntField(
          form.maxSubagentDepth,
          "Max sub-agent depth",
          { min: 1 },
        )
        const summarizationModels = form.summarizationModels
          .map((m) => m.trim())
          .filter((m) => m.length > 0)

        // Default models (agents.defaults.models): ordered list tried in order.
        const defaultModels = form.defaultModels
          .map((s) => s.trim())
          .filter((s) => s.length > 0)

        // Default temperature: number in [0,2], or null to clear when blank.
        const tempRaw = form.defaultTemperature.trim()
        let defaultTemperaturePayload: number | null = null
        if (tempRaw !== "") {
          const tp = Number(tempRaw)
          if (Number.isNaN(tp) || tp < 0 || tp > 2) {
            throw new Error(
              "Default temperature must be a number between 0 and 2.",
            )
          }
          defaultTemperaturePayload = tp
        }
        const compressNormalPercent = parseOptionalIntField(
          form.compressNormalPercent,
          "Normal compression threshold",
          { min: 0, max: 100 },
        )
        const compressSafetyPercent = parseOptionalIntField(
          form.compressSafetyPercent,
          "Emergency compression threshold",
          { min: 0, max: 100 },
        )
        const compressMinPercent = parseOptionalIntField(
          form.compressMinPercent,
          "Minimum context threshold",
          { min: 0, max: 100 },
        )
        const compressMessageThreshold = parseOptionalIntField(
          form.compressMessageThreshold,
          "Message count threshold",
          { min: 0 },
        )
        const compressRetainTokenPercent = parseOptionalIntField(
          form.compressRetainTokenPercent,
          "Tail window size",
          { min: 0, max: 100 },
        )
        const compressRetainMinMessages = parseOptionalIntField(
          form.compressRetainMinMessages,
          "Minimum tail messages",
          { min: 0 },
        )
        const compressTriggerDays = parseOptionalIntField(
          form.compressTriggerDays,
          "Age compaction trigger (days)",
          { min: 0 },
        )
        const compressRetainMaxAgeDays = parseOptionalIntField(
          form.compressRetainMaxAgeDays,
          "Tail age limit (days)",
          { min: 0 },
        )
        const compressRetainMaxTokens = parseOptionalIntField(
          form.compressRetainMaxTokens,
          "Tail token ceiling",
          { min: 0 },
        )
        // The trigger must sit above the retain cap or a compaction fires with
        // nothing old enough to summarize. The backend clamps this too, but
        // catching it here tells the operator instead of silently correcting.
        if (
          compressTriggerDays !== undefined &&
          compressRetainMaxAgeDays !== undefined &&
          compressTriggerDays > 0 &&
          compressRetainMaxAgeDays > 0 &&
          compressTriggerDays < compressRetainMaxAgeDays
        ) {
          throw new Error(
            "Age compaction trigger must be greater than or equal to the tail age limit.",
          )
        }
        const archiveMessageCount = parseIntField(
          form.archiveMessageCount,
          "Archive message count",
          { min: 0 },
        )
        const archiveDays = parseIntField(form.archiveDays, "Archive days", {
          min: 0,
        })
        const summaryMaxCount = parseIntField(
          form.summaryMaxCount,
          "Max summaries kept",
          { min: 0 },
        )
        const summaryRetentionDays = parseIntField(
          form.summaryRetentionDays,
          "Summary retention days",
          { min: 0 },
        )
        const logRetentionDays = parseIntField(
          form.logRetentionDays,
          "Log retention days",
          { min: 0 },
        )
        const evictionProtectTurns = parseIntField(
          form.evictionProtectTurns,
          "Protected age",
          { min: 0 },
        )
        const evictionEvictTurns = parseIntField(
          form.evictionEvictTurns,
          "Evict everything after (turns)",
          { min: 0 },
        )
        const evictionBudgetBytes = parseIntField(
          form.evictionBudgetBytes,
          "Read byte budget",
          { min: 0 },
        )
        // Re-send the full agents.list with default flags flipped only when the
        // default agent actually changed (the patch replaces the array wholesale).
        const defaultAgentChanged =
          form.defaultAgentId !== baselineRef.current.defaultAgentId
        const agentListPayload = defaultAgentChanged
          ? rawAgentList.map((a) => {
              const next = { ...a }
              if (String(a.id ?? "") === form.defaultAgentId) {
                next.default = true
              } else {
                delete next.default
              }
              return next
            })
          : undefined

        // No gateway.* here: the listeners are the Network page's, and a
        // second writer would overwrite what was saved there.
        patch = {
          // Sent even when blank so the name can be cleared (the merge patch
          // keeps a key it does not see); the backend validates it.
          operator: {
            name: form.operatorName.trim(),
          },
          agents: {
            base_dir: baseDir,
            common_dir: form.commonDir.trim(),
            defaults: {
              restrict_to_workspace: form.restrictToWorkspace,
              stream_tool_activity: form.streamToolActivity,
              max_tokens: maxTokens,
              max_tool_iterations: maxToolIterations,
              max_subagent_depth: maxSubagentDepth,
              request_timeout: requestTimeout,
              turn_timeout: turnTimeout,
              models: defaultModels,
              temperature: defaultTemperaturePayload,
              compression: {
                trigger: nullableInts({
                  normal_percent: compressNormalPercent,
                  safety_percent: compressSafetyPercent,
                  min_percent: compressMinPercent,
                  message_count: compressMessageThreshold,
                  days: compressTriggerDays,
                }),
                retain: nullableInts({
                  token_percent: compressRetainTokenPercent,
                  min_messages: compressRetainMinMessages,
                  max_age_days: compressRetainMaxAgeDays,
                  max_tokens: compressRetainMaxTokens,
                }),
              },
              archive_message_count: archiveMessageCount,
              archive_days: archiveDays,
              summary_max_count: summaryMaxCount,
              summary_retention_days: summaryRetentionDays,
              context_eviction: {
                enabled: form.evictionEnabled,
                notify_user: form.evictionNotifyUser,
                protect_turns: evictionProtectTurns,
                evict_turns: evictionEvictTurns,
                budget_bytes: evictionBudgetBytes,
              },
            },
            ...(agentListPayload ? { list: agentListPayload } : {}),
          },
          summarization: {
            models: summarizationModels,
            debug_capture: form.summarizationDebugCapture,
          },
          devices: {
            enabled: form.devicesEnabled,
            monitor_usb: form.monitorUSB,
          },
          logging: {
            retention_days: logRetentionDays,
          },
          backup: {
            enabled: form.backupEnabled,
            at: form.backupAt.trim() || "03:00",
            retain_days: parseIntField(
              form.backupRetainDays,
              "Backup retention days",
              { min: 1 },
            ),
            // Sent even when blank: the merge patch keeps any key it does not
            // see, so omitting an empty dest would make it impossible to clear.
            // The backend drops an empty string from config.json (omitempty)
            // and falls back to <AGENCY_HOME>/backup.
            dest: form.backupDest.trim(),
          },
          // Blank (or 0) is the default; null removes the key from the file.
          forum: {
            limits: nullableInts({
              max_calls: parseOptionalIntField(
                form.forumMaxCalls,
                t("pages.config.forum_max_calls"),
                { min: 0 },
              ),
              max_duration_seconds: parseOptionalIntField(
                form.forumMaxDurationSeconds,
                t("pages.config.forum_max_duration_seconds"),
                { min: 0 },
              ),
              call_timeout_seconds: parseOptionalIntField(
                form.forumCallTimeoutSeconds,
                t("pages.config.forum_call_timeout_seconds"),
                { min: 0 },
              ),
              max_parallel_calls: parseOptionalIntField(
                form.forumMaxParallelCalls,
                t("pages.config.forum_max_parallel_calls"),
                { min: 0 },
              ),
            }),
          },
          // Blank (or 0) is the default; null removes the key from the file.
          classifiers: {
            ...nullableInts({
              processed_days: parseOptionalIntField(
                form.classifierProcessedDays,
                t("pages.config.classifiers_processed_days"),
                { min: 0 },
              ),
            }),
            limits: nullableInts({
              max_rules: parseOptionalIntField(
                form.classifierMaxRules,
                t("pages.config.classifiers_max_rules"),
                { min: 0 },
              ),
              max_prompt_chars: parseOptionalIntField(
                form.classifierMaxPromptChars,
                t("pages.config.classifiers_max_prompt_chars"),
                { min: 0 },
              ),
              max_item_chars: parseOptionalIntField(
                form.classifierMaxItemChars,
                t("pages.config.classifiers_max_item_chars"),
                { min: 0 },
              ),
              max_items_per_run: parseOptionalIntField(
                form.classifierMaxItemsPerRun,
                t("pages.config.classifiers_max_items_per_run"),
                { min: 0 },
              ),
              max_parallel: parseOptionalIntField(
                form.classifierMaxParallel,
                t("pages.config.classifiers_max_parallel"),
                { min: 0 },
              ),
              max_activity_hours: parseOptionalIntField(
                form.classifierMaxActivityHours,
                t("pages.config.classifiers_max_activity_hours"),
                { min: 0 },
              ),
              max_source_pages: parseOptionalIntField(
                form.classifierMaxSourcePages,
                t("pages.config.classifiers_max_source_pages"),
                { min: 0 },
              ),
              min_every_seconds: parseOptionalIntField(
                form.classifierMinEverySeconds,
                t("pages.config.classifiers_min_every_seconds"),
                { min: 0 },
              ),
            }),
          },
        }
      }
    } catch (err) {
      // Validation error (parseIntField etc.) — show it, don't patch.
      setStatus("error")
      setSaveError(err instanceof Error ? err.message : String(err))
      return
    }

    setSaveError(null)
    setStatus("saving")
    try {
      await patchAppConfig(patch)
      // A model named here may represent a person; refresh the notes.
      void queryClient.invalidateQueries({ queryKey: HUMAN_AGENTS_QUERY_KEY })
      setBaseline(form)
      setStatus("saved")
      clearTimeout(savedTimer.current)
      savedTimer.current = setTimeout(() => setStatus(null), 2000)
    } catch (err) {
      setStatus("error")
      setSaveError(
        err instanceof Error ? err.message : t("pages.config.save_error"),
      )
    }
  }

  return (
    <div className="flex h-full flex-col">
      <PageHeader title={t("navigation.system")}>
        <div className="flex items-center gap-3">
          {status && (
            <span
              className={`text-xs ${status === "error" ? "text-destructive" : status === "saved" ? "text-emerald-500" : "text-muted-foreground"}`}
            >
              {status === "saving"
                ? "Saving…"
                : status === "saved"
                  ? "Saved ✓"
                  : "Save failed"}
            </span>
          )}
          <Button variant="outline" asChild>
            <Link to="/config/raw">
              <IconCode className="size-4" />
              {t("pages.config.open_raw")}
            </Link>
          </Button>
        </div>
      </PageHeader>
      <div className="flex-1 overflow-auto p-3 lg:p-6">
        <div className="w-full max-w-[1000px] space-y-6">
          {isLoading ? (
            <div className="text-muted-foreground py-6 text-sm">
              {t("labels.loading")}
            </div>
          ) : error ? (
            <div className="text-destructive py-6 text-sm">
              {t("pages.config.load_error")}
            </div>
          ) : (
            <div className="space-y-6">
              {saveError && (
                <div className="bg-destructive/10 text-destructive px-3 py-2 text-sm">
                  {saveError}
                </div>
              )}

              <OperatorSection form={form} onFieldChange={updateField} />

              <AgentDefaultsSection form={form} onFieldChange={updateField} />

              <AgentModelDefaultsSection
                form={form}
                onFieldChange={updateField}
                agentOptions={agentOptions}
              />

              <ContextManagementSection
                form={form}
                onFieldChange={updateField}
              />

              <RuntimeSection form={form} onFieldChange={updateField} />

              <BackupSection form={form} onFieldChange={updateField} />

              <ForumSection form={form} onFieldChange={updateField} />

              <ClassifiersSection form={form} onFieldChange={updateField} />

              <DevicesSection form={form} onFieldChange={updateField} />
            </div>
          )}
        </div>
      </div>
    </div>
  )
}
