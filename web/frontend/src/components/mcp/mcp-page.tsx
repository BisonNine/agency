/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { useQuery } from "@tanstack/react-query"
import { useEffect, useRef, useState } from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"

import { getAppConfig, patchAppConfig } from "@/api/channels"
import {
  EMPTY_MCP_FORM,
  type MCPHostForm,
  buildMCPFormFromConfig,
  validateEndpointPath,
  validateListen,
} from "@/components/mcp/form-model"
import {
  DiscoverySection,
  EnableSection,
  ResilienceSection,
  ToolsSection,
  TransportSection,
} from "@/components/mcp/mcp-sections"
import { PageHeader } from "@/components/page-header"

type SaveStatus = "saving" | "saved" | "error" | null

// MCPConfigPage edits the global MCP settings — host transport, tool visibility,
// discovery, and client resilience. The external server list lives on its own
// page (MCPServersPage); this page never touches tools.mcp.servers.
export function MCPConfigPage() {
  const { t } = useTranslation()
  const {
    data: fetchedConfig,
    isPending: loading,
    error: loadQueryError,
  } = useQuery({ queryKey: ["app-config"], queryFn: getAppConfig })

  // The cache may already hold the config on the first render (the page was
  // reached from another page), in which case the "new data" sync below never
  // fires: seed from it. Seeding from the empty form in that case once saved
  // the defaults over the real settings.
  const [form, setForm] = useState<MCPHostForm>(() =>
    fetchedConfig ? buildMCPFormFromConfig(fetchedConfig) : EMPTY_MCP_FORM,
  )
  const [status, setStatus] = useState<SaveStatus>(null)

  // formRef mirrors the latest form so the debounced save reads current values.
  const formRef = useRef<MCPHostForm>(form)
  useEffect(() => {
    formRef.current = form
  }, [form])
  const saveTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const savedTimer = useRef<ReturnType<typeof setTimeout> | undefined>(
    undefined,
  )

  const loadError = loadQueryError
    ? loadQueryError instanceof Error
      ? loadQueryError.message
      : "Failed to load"
    : ""

  // Seed the editable form when a fetch lands. Adjusted during render rather
  // than in an effect so the form is never painted empty for a frame, and it
  // fires only for a genuinely new fetch result — never clobbering edits since.
  const [syncedConfig, setSyncedConfig] = useState(fetchedConfig)
  if (fetchedConfig && fetchedConfig !== syncedConfig) {
    setSyncedConfig(fetchedConfig)
    setForm(buildMCPFormFromConfig(fetchedConfig))
  }

  // Clear timers on unmount.
  useEffect(
    () => () => {
      clearTimeout(saveTimer.current)
      clearTimeout(savedTimer.current)
    },
    [],
  )

  const clean = (ps: string[]) =>
    ps.map((p) => p.trim()).filter((p) => p !== "")

  // doSave persists whatever is currently valid. Validation-gated per block so an
  // invalid listen/endpoint never blocks a visibility/discovery/resilience change.
  // Does NOT touch tools.mcp.servers (owned by the Servers page) and does NOT
  // refetch config, so in-progress edits survive.
  const doSave = async () => {
    const f = formRef.current
    const listenErr = validateListen(f.listen)
    const pathErr = validateEndpointPath(f.endpointPath)

    const patch: Record<string, unknown> = {}
    if (!listenErr && !pathErr) {
      patch.mcp_host = {
        enabled: f.enabled,
        auto_enable: f.autoEnable,
        listen: f.listen.trim(),
        endpoint_path: f.endpointPath.trim(),
        internal_tools: clean(f.internalToolPatterns),
        external_tools: clean(f.externalToolPatterns),
      }
    }
    // tools.discovery + tools.mcp resilience knobs. A JSON merge patch leaves
    // tools.mcp.servers untouched because we never include that key here.
    const toolsPatch: Record<string, unknown> = {}
    if (!listenErr && !pathErr) {
      toolsPatch.discovery = {
        enabled: f.discoveryEnabled,
        always_shown_namespaces: clean(f.alwaysShownNamespaces),
      }
    }
    toolsPatch.mcp = {
      reconnect_cooldown_seconds: f.reconnectCooldownSeconds,
      call_timeout_seconds: f.callTimeoutSeconds,
      liveness_probe_seconds: f.livenessProbeSeconds,
    }
    patch.tools = toolsPatch

    if (Object.keys(patch).length === 0) {
      setStatus("error")
      return
    }

    setStatus("saving")
    try {
      await patchAppConfig(patch)
      if (listenErr || pathErr) {
        setStatus("error")
      } else {
        setStatus("saved")
        clearTimeout(savedTimer.current)
        savedTimer.current = setTimeout(() => setStatus(null), 2000)
      }
    } catch (e) {
      setStatus("error")
      toast.error(e instanceof Error ? e.message : t("pages.mcp.save_error"))
    }
  }

  const scheduleSave = () => {
    clearTimeout(saveTimer.current)
    saveTimer.current = setTimeout(() => void doSave(), 600)
  }

  const updateField = <K extends keyof MCPHostForm>(
    key: K,
    value: MCPHostForm[K],
  ) => {
    setForm((prev) => ({ ...prev, [key]: value }))
    scheduleSave()
  }

  return (
    <div className="flex h-full flex-col">
      <PageHeader title={t("navigation.mcp_config")}>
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
      </PageHeader>
      <div className="flex-1 overflow-auto p-3 lg:p-6">
        <div className="w-full max-w-[1000px] space-y-6">
          {loading ? (
            <div className="text-muted-foreground py-6 text-sm">
              {t("labels.loading")}
            </div>
          ) : loadError ? (
            <div className="text-destructive py-6 text-sm">
              {t("pages.mcp.load_error")}
            </div>
          ) : (
            <div className="space-y-6">
              <EnableSection form={form} onFieldChange={updateField} />

              <TransportSection form={form} onFieldChange={updateField} />

              <ToolsSection
                title={t("pages.mcp.sections.internal_tools")}
                description={t("pages.mcp.internal_tools_desc")}
                note={t("pages.mcp.internal_tools_note")}
                patterns={form.internalToolPatterns}
                onChange={(next) => updateField("internalToolPatterns", next)}
              />

              <ToolsSection
                title={t("pages.mcp.sections.external_tools")}
                description={t("pages.mcp.external_tools_desc")}
                note={t("pages.mcp.external_tools_note")}
                patterns={form.externalToolPatterns}
                onChange={(next) => updateField("externalToolPatterns", next)}
              />

              <DiscoverySection
                discoveryEnabled={form.discoveryEnabled}
                alwaysShownNamespaces={form.alwaysShownNamespaces}
                onFieldChange={updateField}
                onNamespacesChange={(next) =>
                  updateField("alwaysShownNamespaces", next)
                }
              />

              <ResilienceSection
                reconnectCooldownSeconds={form.reconnectCooldownSeconds}
                callTimeoutSeconds={form.callTimeoutSeconds}
                livenessProbeSeconds={form.livenessProbeSeconds}
                onFieldChange={updateField}
              />
            </div>
          )}
        </div>
      </div>
    </div>
  )
}
