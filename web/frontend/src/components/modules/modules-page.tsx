/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"

import { type ModulesResponse, getModules, setModule } from "@/api/modules"
import { PageHeader } from "@/components/page-header"
import { Switch } from "@/components/ui/switch"

// One row per module, each with a switch for the whole install. The list,
// the names and the descriptions come from the server (GET /api/modules), so
// a module added there appears here with no change to this page.

const QUERY_KEY = ["modules"]

export function ModulesPage() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { data, isLoading, isError } = useQuery<ModulesResponse>({
    queryKey: QUERY_KEY,
    queryFn: getModules,
  })
  const change = useMutation({
    mutationFn: ({ id, enabled }: { id: string; enabled: boolean }) =>
      setModule(id, enabled),
    onSuccess: (res) => {
      queryClient.setQueryData(QUERY_KEY, res)
      // Check up has a row per module.
      void queryClient.invalidateQueries({ queryKey: ["report-assessment"] })
    },
  })
  const pendingId = change.isPending ? change.variables?.id : undefined

  return (
    <div className="flex h-full flex-col">
      <PageHeader title={t("pages.modules.title")} />
      <div className="flex-1 overflow-auto px-4 pb-6 sm:px-6">
        {isLoading ? (
          <div className="text-muted-foreground text-sm">
            {t("labels.loading")}
          </div>
        ) : isError || !data ? (
          <div className="text-destructive text-sm">
            {t("pages.modules.load_error")}
          </div>
        ) : (
          <div className="max-w-3xl space-y-4">
            <p className="text-muted-foreground text-sm">
              {t("pages.modules.intro")}
            </p>
            {change.isError ? (
              <p
                role="alert"
                data-testid="modules-error"
                className="text-destructive text-sm"
              >
                {t("pages.modules.save_error", {
                  error: change.error.message,
                })}
              </p>
            ) : null}
            <ul
              data-testid="modules-list"
              className="border-border/40 divide-border/30 divide-y border-y"
            >
              {data.modules.map((mod) => {
                const labelId = `module-${mod.id}-name`
                const descId = `module-${mod.id}-desc`
                return (
                  <li
                    key={mod.id}
                    data-testid={`module-${mod.id}`}
                    className="flex items-start justify-between gap-6 py-4"
                  >
                    <div className="min-w-0 space-y-1">
                      <div
                        id={labelId}
                        className="text-foreground text-sm font-medium"
                      >
                        {mod.name}
                        <span
                          data-testid={`module-${mod.id}-state`}
                          className="text-muted-foreground ml-2 text-xs font-normal"
                        >
                          {mod.enabled
                            ? t("pages.modules.on")
                            : t("pages.modules.off")}
                        </span>
                      </div>
                      <p
                        id={descId}
                        className="text-muted-foreground text-sm break-words"
                      >
                        {mod.description}
                      </p>
                    </div>
                    <Switch
                      className="mt-1"
                      checked={mod.enabled}
                      disabled={change.isPending}
                      aria-labelledby={labelId}
                      aria-describedby={descId}
                      aria-busy={pendingId === mod.id}
                      data-testid={`module-${mod.id}-switch`}
                      onCheckedChange={(enabled) =>
                        change.mutate({ id: mod.id, enabled })
                      }
                    />
                  </li>
                )
              })}
            </ul>
          </div>
        )}
      </div>
    </div>
  )
}
